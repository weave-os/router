package trafficcapture

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedactURLError(t *testing.T) {
	t.Run("nil_and_non_url_errors_pass_through", func(t *testing.T) {
		assert.Nil(t, RedactURLError(nil))
		plain := errors.New("connection refused")
		assert.Same(t, plain, RedactURLError(plain))
	})

	t.Run("clean_url_error_is_returned_unchanged", func(t *testing.T) {
		orig := &url.Error{
			Op:  "Post",
			URL: "https://generativelanguage.googleapis.com/v1beta/models/gemini:generateContent?alt=sse",
			Err: context.DeadlineExceeded,
		}
		assert.Same(t, orig, RedactURLError(orig))
	})

	t.Run("direct_url_error_redacts_query_and_userinfo_preserving_cause", func(t *testing.T) {
		orig := &url.Error{
			Op:  "Post",
			URL: "https://alice:topsecret@generativelanguage.googleapis.com/v1beta/models/gemini:generateContent?key=AIzaSecret123&alt=sse",
			Err: context.DeadlineExceeded,
		}
		redacted := RedactURLError(orig)
		require.Error(t, redacted)
		assert.NotContains(t, redacted.Error(), "AIzaSecret123")
		assert.NotContains(t, redacted.Error(), "topsecret")
		assert.Contains(t, redacted.Error(), "key=%5BREDACTED%5D")
		assert.Contains(t, redacted.Error(), "alt=sse")
		assert.ErrorIs(t, redacted, context.DeadlineExceeded)

		var target *url.Error
		require.ErrorAs(t, redacted, &target)
		assert.True(t, target.Timeout())
		assert.NotContains(t, target.URL, "AIzaSecret123")
	})

	t.Run("wrapped_url_error_redacts_message_and_errors_as_target", func(t *testing.T) {
		inner := &url.Error{
			Op:  "Post",
			URL: "https://generativelanguage.googleapis.com/v1beta/models/gemini:generateContent?api_key=sk-secret-42&alt=sse",
			Err: context.Canceled,
		}
		wrapped := fmt.Errorf("upstream passthrough call: %w", inner)
		redacted := RedactURLError(wrapped)
		require.Error(t, redacted)
		assert.NotContains(t, redacted.Error(), "sk-secret-42")
		assert.Contains(t, redacted.Error(), "upstream passthrough call:")
		assert.Contains(t, redacted.Error(), "api_key=%5BREDACTED%5D")
		assert.Contains(t, redacted.Error(), "alt=sse")
		assert.ErrorIs(t, redacted, context.Canceled)

		var target *url.Error
		require.ErrorAs(t, redacted, &target)
		assert.NotContains(t, target.URL, "sk-secret-42")
		assert.Contains(t, target.URL, "api_key=%5BREDACTED%5D")
	})
}

func TestRedactURLError_JoinedAndCustomWrappers(t *testing.T) {
	t.Run("joined_errors_redact_every_secret_branch", func(t *testing.T) {
		clean := &url.Error{
			Op:  "Get",
			URL: "https://upstream.example/health?alt=sse",
			Err: errors.New("eof"),
		}
		firstSecret := &url.Error{
			Op:  "Post",
			URL: "https://upstream.example/a?key=secret-one&alt=sse",
			Err: context.DeadlineExceeded,
		}
		secondSecret := &url.Error{
			Op:  "Post",
			URL: "https://upstream.example/b?api_key=secret-two",
			Err: context.Canceled,
		}
		joined := errors.Join(clean, firstSecret, secondSecret)
		redacted := RedactURLError(joined)
		require.Error(t, redacted)
		assert.NotContains(t, redacted.Error(), "secret-one")
		assert.NotContains(t, redacted.Error(), "secret-two")
		assert.Contains(t, redacted.Error(), "key=%5BREDACTED%5D")
		assert.Contains(t, redacted.Error(), "api_key=%5BREDACTED%5D")
		assert.ErrorIs(t, redacted, context.DeadlineExceeded)
		assert.ErrorIs(t, redacted, context.Canceled)
	})

	t.Run("uncomparable_error_value_does_not_panic", func(t *testing.T) {
		errVal := uncomparableError{details: []string{"boom"}}
		wrapped := &url.Error{
			Op:  "Post",
			URL: "https://upstream.example/v1?alt=sse",
			Err: errVal,
		}
		assert.NotPanics(t, func() {
			got := RedactURLError(wrapped)
			assert.Equal(t, wrapped.Error(), got.Error())
		})
	})

	t.Run("custom_outer_wrapper_cannot_leak_original_chain_via_errors_as", func(t *testing.T) {
		outer := &customOuterError{
			code: "E_UPSTREAM",
			inner: &url.Error{
				Op:  "Post",
				URL: "https://upstream.example/v1?key=custom-secret",
				Err: context.DeadlineExceeded,
			},
		}
		redacted := RedactURLError(outer)
		require.Error(t, redacted)
		assert.NotContains(t, redacted.Error(), "custom-secret")
		assert.Contains(t, redacted.Error(), "key=%5BREDACTED%5D")
		assert.ErrorIs(t, redacted, context.DeadlineExceeded)
		assert.ErrorIs(t, redacted, errCustomOuterSentinel)

		var matchedOuter *customOuterError
		assert.False(t, errors.As(redacted, &matchedOuter), "unredacted outer wrapper must not be recoverable")

		var matchedNetErr net.Error
		require.ErrorAs(t, redacted, &matchedNetErr)
		assert.True(t, matchedNetErr.Timeout())
		assert.NotContains(t, matchedNetErr.Error(), "custom-secret")

		var matchedURL *url.Error
		require.ErrorAs(t, redacted, &matchedURL)
		assert.NotContains(t, matchedURL.URL, "custom-secret")
	})
}

func TestRedactURLError_NestedAndAsOnlyWrappers(t *testing.T) {
	t.Run("nested_url_error_redacts_inner_secret_and_aws_session_token", func(t *testing.T) {
		nested := &url.Error{
			Op:  "Post",
			URL: "https://upstream.example/outer?X-Amz-Security-Token=aws-sts-secret&alt=sse",
			Err: &url.Error{
				Op:  "Get",
				URL: "https://upstream.example/inner?key=inner-secret",
				Err: context.DeadlineExceeded,
			},
		}
		redacted := RedactURLError(nested)
		require.Error(t, redacted)
		assert.NotContains(t, redacted.Error(), "aws-sts-secret")
		assert.NotContains(t, redacted.Error(), "inner-secret")
		assert.Contains(t, redacted.Error(), "X-Amz-Security-Token=%5BREDACTED%5D")
		assert.Contains(t, redacted.Error(), "key=%5BREDACTED%5D")
		assert.Contains(t, redacted.Error(), "alt=sse")
		assert.ErrorIs(t, redacted, context.DeadlineExceeded)
	})

	t.Run("as_only_wrapper_without_unwrap_redacts_exposed_url_error", func(t *testing.T) {
		asOnly := &asOnlyURLError{
			target: &url.Error{
				Op:  "Post",
				URL: "https://upstream.example/v1?key=as-only-secret",
				Err: context.Canceled,
			},
		}
		redacted := RedactURLError(asOnly)
		require.Error(t, redacted)
		assert.NotContains(t, redacted.Error(), "as-only-secret")
		assert.Contains(t, redacted.Error(), "key=%5BREDACTED%5D")
		assert.ErrorIs(t, redacted, context.Canceled)

		var matchedURL *url.Error
		require.ErrorAs(t, redacted, &matchedURL)
		assert.NotContains(t, matchedURL.URL, "as-only-secret")
	})
}

type asOnlyURLError struct {
	target *url.Error
}

func (e *asOnlyURLError) Error() string {
	return "as-only: " + e.target.Error()
}

func (e *asOnlyURLError) As(target any) bool {
	urlTarget, ok := target.(**url.Error)
	if !ok {
		return false
	}
	*urlTarget = e.target
	return true
}

var errCustomOuterSentinel = errors.New("custom outer sentinel")

type customOuterError struct {
	code  string
	inner error
}

func (e *customOuterError) Error() string {
	return e.code + ": " + e.inner.Error()
}

func (e *customOuterError) Unwrap() error {
	return e.inner
}

func (e *customOuterError) Is(target error) bool {
	return target == errCustomOuterSentinel
}

type uncomparableError struct {
	details []string
}

func (e uncomparableError) Error() string {
	return "uncomparable"
}
