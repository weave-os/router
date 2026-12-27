package feedback_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	feedbackapi "weave-os/router/internal/api/feedback"
	"weave-os/router/internal/feedback"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeFeedbackRepo struct {
	ctxResult feedback.FeedbackContext
	ctxErr    error
	upserts   []feedback.UpsertFeedbackParams
}

func (f *fakeFeedbackRepo) Upsert(_ context.Context, p feedback.UpsertFeedbackParams) error {
	f.upserts = append(f.upserts, p)
	return nil
}

func (f *fakeFeedbackRepo) GetContext(_ context.Context, _, _ string) (feedback.FeedbackContext, error) {
	return f.ctxResult, f.ctxErr
}

func newLinks(repo feedback.FeedbackRepository, signer *feedback.Signer) *feedback.Links {
	return feedback.NewLinks(repo, signer, "https://router.example.com", nil, time.Now)
}

func TestGetContextHandler_ValidTokenReturnsContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{ctxResult: feedback.FeedbackContext{
		RequestID:      "req-1",
		ChosenModel:    "claude-haiku-4-5",
		ChosenProvider: "anthropic",
		ClientApp:      "claude-code",
		RoutedAt:       time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC),
		Rating:         "up",
	}}
	engine := gin.New()
	engine.GET("/v1/feedback/link/:token", feedbackapi.GetContextHandler(newLinks(repo, signer)))

	tok := signer.Mint("inst-1", "org-1", "req-1", "user-1")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/link/"+tok, nil))

	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "req-1", got["request_id"])
	assert.Equal(t, "claude-haiku-4-5", got["chosen_model"])
	assert.Equal(t, "anthropic", got["chosen_provider"])
	fb, ok := got["feedback"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "up", fb["rating"])
}

func TestGetContextHandler_UnknownRequestStillRenders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{ctxErr: sql.ErrNoRows}
	engine := gin.New()
	engine.GET("/v1/feedback/link/:token", feedbackapi.GetContextHandler(newLinks(repo, signer)))

	tok := signer.Mint("inst-1", "org-1", "req-1", "")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/link/"+tok, nil))

	require.Equal(t, http.StatusOK, rec.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "req-1", got["request_id"])
	assert.Nil(t, got["feedback"])
}

func TestGetContextHandler_InvalidTokenReturns404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	engine := gin.New()
	engine.GET("/v1/feedback/link/:token", feedbackapi.GetContextHandler(newLinks(&fakeFeedbackRepo{}, signer)))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/link/bogus.token", nil))

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestGetContextHandler_ExpiredTokenReturns410(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Nanosecond)
	engine := gin.New()
	engine.GET("/v1/feedback/link/:token", feedbackapi.GetContextHandler(newLinks(&fakeFeedbackRepo{}, signer)))

	tok := signer.Mint("inst-1", "org-1", "req-1", "")
	time.Sleep(2 * time.Millisecond)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/link/"+tok, nil))

	assert.Equal(t, http.StatusGone, rec.Code)
}

func TestSubmitHandler_ValidSubmissionPersists(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}
	engine := gin.New()
	engine.POST("/v1/feedback/link", feedbackapi.SubmitHandler(newLinks(repo, signer)))

	tok := signer.Mint("inst-1", "org-1", "req-1", "user-1")
	body := `{"token":"` + tok + `","rating":"down","comment":"  routed to a weak model  "}`
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/feedback/link", strings.NewReader(body)))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, repo.upserts, 1)
	up := repo.upserts[0]
	assert.Equal(t, "inst-1", up.InstallationID)
	assert.Equal(t, "org-1", up.ExternalID)
	assert.Equal(t, "req-1", up.RequestID)
	assert.Equal(t, "down", up.Rating)
	assert.Equal(t, "user-1", up.RouterUserID)
	require.NotNil(t, up.Comment)
	assert.Equal(t, "routed to a weak model", *up.Comment)
}

func TestSubmitHandler_RejectsInvalidRating(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}
	engine := gin.New()
	engine.POST("/v1/feedback/link", feedbackapi.SubmitHandler(newLinks(repo, signer)))

	tok := signer.Mint("inst-1", "org-1", "req-1", "")
	body := `{"token":"` + tok + `","rating":"meh"}`
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/feedback/link", strings.NewReader(body)))

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, repo.upserts)
}

func TestSubmitHandler_RejectsOversizedBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}
	engine := gin.New()
	engine.POST("/v1/feedback/link", feedbackapi.SubmitHandler(newLinks(repo, signer)))

	tok := signer.Mint("inst-1", "org-1", "req-1", "")
	body := `{"token":"` + tok + `","rating":"up","comment":"` + strings.Repeat("x", 64*1024) + `"}`
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/feedback/link", strings.NewReader(body)))

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, repo.upserts)
}

func TestSubmitHandler_CommentLengthLimit(t *testing.T) {
	const commentByteLimit = 2048

	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	token := signer.Mint("inst-1", "org-1", "req-1", "user-1")

	cases := []struct {
		name       string
		rating     string
		comment    string
		wantStatus int
		wantError  string
		wantBytes  int
	}{
		{
			name:       "accepts_ascii_at_limit_after_trim",
			rating:     "up",
			comment:    "  " + strings.Repeat("a", commentByteLimit) + "  ",
			wantStatus: http.StatusOK,
			wantBytes:  commentByteLimit,
		},
		{
			name:       "accepts_multibyte_at_byte_limit",
			rating:     "up",
			comment:    strings.Repeat("😀", commentByteLimit/4),
			wantStatus: http.StatusOK,
			wantBytes:  commentByteLimit,
		},
		{
			name:       "rejects_ascii_over_limit",
			rating:     "down",
			comment:    strings.Repeat("a", commentByteLimit+1),
			wantStatus: http.StatusBadRequest,
			wantError:  "comment_too_long",
		},
		{
			name:       "rejects_multibyte_over_byte_limit",
			rating:     "up",
			comment:    strings.Repeat("😀", commentByteLimit/4+1),
			wantStatus: http.StatusBadRequest,
			wantError:  "comment_too_long",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeFeedbackRepo{}
			engine := gin.New()
			engine.POST("/v1/feedback/link", feedbackapi.SubmitHandler(newLinks(repo, signer)))

			body := `{"token":"` + token + `","rating":"` + tc.rating + `","comment":"` + tc.comment + `"}`
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/feedback/link", strings.NewReader(body)))

			require.Equal(t, tc.wantStatus, rec.Code)
			if tc.wantError != "" {
				var resp map[string]string
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
				assert.Equal(t, tc.wantError, resp["error"])
				assert.Empty(t, repo.upserts)
				return
			}
			require.Len(t, repo.upserts, 1)
			require.NotNil(t, repo.upserts[0].Comment)
			assert.Len(t, *repo.upserts[0].Comment, tc.wantBytes)
		})
	}
}

func TestSubmitHandler_BlankCommentIsStoredAsNoComment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}
	engine := gin.New()
	engine.POST("/v1/feedback/link", feedbackapi.SubmitHandler(newLinks(repo, signer)))

	tok := signer.Mint("inst-1", "org-1", "req-1", "")
	body := `{"token":"` + tok + `","rating":"up","comment":"   "}`
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/feedback/link", strings.NewReader(body)))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, repo.upserts, 1)
	assert.Nil(t, repo.upserts[0].Comment)
}

func TestSubmitHandler_InvalidTokenReturns404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}
	engine := gin.New()
	engine.POST("/v1/feedback/link", feedbackapi.SubmitHandler(newLinks(repo, signer)))

	body := `{"token":"bogus.token","rating":"up"}`
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/feedback/link", strings.NewReader(body)))

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Empty(t, repo.upserts)
}

func rateEngine(repo feedback.FeedbackRepository, signer *feedback.Signer) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/v1/feedback/rate", feedbackapi.RateHandler(newLinks(repo, signer)))
	return engine
}

func TestRateHandler_OneClickUpPersists(t *testing.T) {
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}
	tok := signer.Mint("inst-1", "org-1", "req-1", "user-1")

	rec := httptest.NewRecorder()
	rateEngine(repo, signer).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/rate?t="+tok+"&r=up", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, repo.upserts, 1)
	up := repo.upserts[0]
	assert.Equal(t, "req-1", up.RequestID)
	assert.Equal(t, "up", up.Rating)
	assert.Equal(t, "user-1", up.RouterUserID)
	assert.Nil(t, up.Comment, "one-click ratings carry no comment")
	assert.Contains(t, rec.Body.String(), "Thank you for your feedback!")
	assert.Contains(t, rec.Body.String(), "/v1/feedback/assets/wooly-wave.png")
	assert.Contains(t, rec.Body.String(), "/v1/feedback/assets/weave.svg")
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
}

func TestRateHandler_OneClickDownPersists(t *testing.T) {
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}
	tok := signer.Mint("inst-1", "org-1", "req-2", "")

	rec := httptest.NewRecorder()
	rateEngine(repo, signer).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/rate?t="+tok+"&r=down", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, repo.upserts, 1)
	assert.Equal(t, "down", repo.upserts[0].Rating)
}

func TestRateHandler_RejectsBadRating(t *testing.T) {
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}
	tok := signer.Mint("inst-1", "org-1", "req-1", "")

	rec := httptest.NewRecorder()
	rateEngine(repo, signer).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/rate?t="+tok+"&r=meh", nil))

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, repo.upserts)
}

func TestRateHandler_InvalidTokenReturns404(t *testing.T) {
	signer := feedback.NewSigner("secret", time.Hour)
	repo := &fakeFeedbackRepo{}

	rec := httptest.NewRecorder()
	rateEngine(repo, signer).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/rate?t=bogus.token&r=up", nil))

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Empty(t, repo.upserts)
}

func TestRateHandler_ExpiredTokenReturns410(t *testing.T) {
	signer := feedback.NewSigner("secret", time.Nanosecond)
	repo := &fakeFeedbackRepo{}
	tok := signer.Mint("inst-1", "org-1", "req-1", "")
	time.Sleep(2 * time.Millisecond)

	rec := httptest.NewRecorder()
	rateEngine(repo, signer).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/feedback/rate?t="+tok+"&r=up", nil))

	assert.Equal(t, http.StatusGone, rec.Code)
	assert.Empty(t, repo.upserts)
}
