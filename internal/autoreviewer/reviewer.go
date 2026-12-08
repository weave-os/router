package autoreviewer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/policy"
)

const reviewResponseLimit = 128 * 1024

type Reviewer struct {
	plans        *policy.PlanResolver
	executor     *dispatch.Executor
	fireworksKey string
	baseURL      string
}

func New(plans *policy.PlanResolver, executor *dispatch.Executor, fireworksKey, baseURL string) (*Reviewer, error) {
	if plans == nil || executor == nil || strings.TrimSpace(fireworksKey) != "" && strings.TrimSpace(baseURL) == "" {
		return nil, errors.New("auto-mode reviewer requires policy resolver, executor, and a base URL for its platform key")
	}
	return &Reviewer{plans: plans, executor: executor, fireworksKey: strings.TrimSpace(fireworksKey), baseURL: baseURL}, nil
}

type chatRole string

const (
	chatRoleSystem chatRole = "system"
	chatRoleUser   chatRole = "user"
)

type chatMessage struct {
	Role    chatRole `json:"role"`
	Content string   `json:"content"`
}

type chatFinishReason string

const chatFinishStop chatFinishReason = "stop"

var jsonObjectFormat = json.RawMessage(`{"type":"json_object"}`)

func (r *Reviewer) Review(ctx context.Context, request autoreview.Request) (autoreview.Review, error) {
	creds, err := r.laneCredentials(request.Lane)
	if err != nil {
		return autoreview.Review{}, err
	}
	prompt, err := autoreview.UserPrompt(request)
	if err != nil {
		return autoreview.Review{}, fmt.Errorf("render auto-mode review prompt: %w", err)
	}
	plan, err := r.plans.Resolve(policy.ResolutionRequest{
		Purpose: policy.PurposeAutoModeReview,
		RouterRequest: router.Request{
			EnabledProviders:     map[string]struct{}{request.Lane.Provider: {}},
			EstimatedInputTokens: (len(prompt) + len(autoreview.SystemPrompt)) / 3,
		},
	})
	if err != nil {
		return autoreview.Review{}, fmt.Errorf("resolve auto-mode reviewer: %w", err)
	}
	if plan.SelectedTarget().Provider != request.Lane.Provider {
		return autoreview.Review{}, fmt.Errorf("auto-mode reviewer resolved %s outside its %s lane", plan.SelectedTarget().Provider, request.Lane.Provider)
	}
	if err := ctx.Err(); err != nil {
		return autoreview.Review{}, err
	}
	callCtx, cancel := context.WithCancel(requestcontext.WithoutValues(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	callCtx = requestcontext.WithCredentials(callCtx, creds)
	var review autoreview.Review
	transport := dispatch.Buffered{
		Reason: string(policy.PurposeAutoModeReview),
		Prepare: func(prepareCtx context.Context, attempt dispatch.Attempt) (providers.PreparedRequest, *http.Request, error) {
			return prepareReviewCall(prepareCtx, attempt.Target, prompt, plan.Budget().MaxOutputTokens)
		},
		Consume: func(_ context.Context, attempt dispatch.Attempt, response *http.Response) error {
			defer func() { _ = response.Body.Close() }()
			if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
				return &providers.UpstreamStatusError{Status: response.StatusCode}
			}
			encoded, readErr := io.ReadAll(io.LimitReader(response.Body, reviewResponseLimit+1))
			if readErr != nil {
				return fmt.Errorf("read auto-mode review response: %w", readErr)
			}
			if len(encoded) > reviewResponseLimit {
				return errors.New("auto-mode review response exceeds size limit")
			}
			if attempt.Target.Provider == providers.ProviderAnthropic {
				review, readErr = parseMessagesReview(encoded)
			} else {
				review, readErr = parseReview(encoded)
			}
			return readErr
		},
	}.Transport()
	_, err = r.executor.Run(callCtx, inference.InvocationRequest{Purpose: policy.PurposeAutoModeReview, RequestID: request.RequestID}, plan, transport)
	if err != nil && ctx.Err() != nil {
		return review, ctx.Err()
	}
	return review, err
}

func (r *Reviewer) laneCredentials(lane autoreview.Lane) (*requestcontext.Credentials, error) {
	switch {
	case lane.Provider == providers.ProviderFireworks && r.fireworksKey != "":
		return &requestcontext.Credentials{APIKey: []byte(r.fireworksKey), BaseURL: r.baseURL}, nil
	case lane.Provider == providers.ProviderAnthropic && lane.Credentials != nil && len(lane.Credentials.APIKey) > 0:
		return lane.Credentials, nil
	default:
		return nil, fmt.Errorf("auto-mode reviewer has no credential for the %q lane", lane.Provider)
	}
}

func prepareReviewCall(ctx context.Context, target inference.Target, prompt string, maxTokens int) (providers.PreparedRequest, *http.Request, error) {
	if target.Provider == providers.ProviderAnthropic {
		body, err := json.Marshal(struct {
			Model       string        `json:"model"`
			System      string        `json:"system"`
			Messages    []chatMessage `json:"messages"`
			MaxTokens   int           `json:"max_tokens"`
			Temperature float64       `json:"temperature"`
			Stream      bool          `json:"stream"`
		}{Model: target.UpstreamID, System: autoreview.SystemPrompt, Messages: []chatMessage{{Role: chatRoleUser, Content: prompt}}, MaxTokens: maxTokens})
		if err != nil {
			return providers.PreparedRequest{}, nil, err
		}
		prepared := providers.PreparedRequest{Body: body, Headers: make(http.Header)}
		prepared.Headers.Set("anthropic-version", "2023-06-01")
		upstream := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", bytes.NewReader(body))
		upstream.Header.Set("Content-Type", "application/json")
		return prepared, upstream, nil
	}
	body, err := json.Marshal(struct {
		Model          string          `json:"model"`
		Messages       []chatMessage   `json:"messages"`
		ResponseFormat json.RawMessage `json:"response_format"`
		MaxTokens      int             `json:"max_tokens"`
		Temperature    float64         `json:"temperature"`
		Stream         bool            `json:"stream"`
	}{Model: target.UpstreamID, Messages: []chatMessage{{Role: chatRoleSystem, Content: autoreview.SystemPrompt}, {Role: chatRoleUser, Content: prompt}}, ResponseFormat: jsonObjectFormat, MaxTokens: maxTokens})
	if err != nil {
		return providers.PreparedRequest{}, nil, err
	}
	upstream := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	upstream.Header.Set("Content-Type", "application/json")
	return providers.PreparedRequest{Body: body, Headers: make(http.Header)}, upstream, nil
}

func parseReview(encoded []byte) (autoreview.Review, error) {
	var response struct {
		Choices []struct {
			FinishReason chatFinishReason `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens        int      `json:"prompt_tokens"`
			CompletionTokens    int      `json:"completion_tokens"`
			Cost                *float64 `json:"cost"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(encoded, &response); err != nil {
		return autoreview.Review{}, errors.New("invalid auto-mode review response envelope")
	}
	var review autoreview.Review
	if usage := response.Usage; usage != nil && usage.PromptTokens >= 0 && usage.CompletionTokens >= 0 && usage.PromptTokensDetails.CachedTokens >= 0 && usage.PromptTokensDetails.CachedTokens <= usage.PromptTokens {
		if usage.Cost != nil && *usage.Cost >= 0 {
			review.CostUSD, review.CostKnown = *usage.Cost, true
		} else if pricing, found := catalog.PriceFor(providers.ProviderFireworks, policy.AutoModeReviewModel); found {
			review.CostUSD = catalog.EffectiveInputCost(usage.PromptTokens, 0, usage.PromptTokensDetails.CachedTokens, pricing, providers.ProviderFireworks, catalog.UsageModifiers{}) + catalog.EffectiveOutputCost(usage.PromptTokens, usage.CompletionTokens, pricing, catalog.UsageModifiers{})
			review.CostKnown = true
		}
	}
	if len(response.Choices) != 1 || response.Choices[0].FinishReason != chatFinishStop {
		return review, fmt.Errorf("%w: response has no complete reply", autoreview.ErrInvalidReply)
	}
	verdicts, err := autoreview.ParseReply(response.Choices[0].Message.Content)
	if err != nil {
		return review, err
	}
	review.Verdicts = verdicts
	return review, nil
}

type messagesStopReason string

type messagesBlockType string

const (
	messagesStopEndTurn messagesStopReason = "end_turn"
	messagesTextBlock   messagesBlockType  = "text"
)

func parseMessagesReview(encoded []byte) (autoreview.Review, error) {
	var response struct {
		StopReason messagesStopReason `json:"stop_reason"`
		Content    []struct {
			Type messagesBlockType `json:"type"`
			Text string            `json:"text"`
		} `json:"content"`
		Usage *struct {
			InputTokens          int `json:"input_tokens"`
			OutputTokens         int `json:"output_tokens"`
			CacheReadInputTokens int `json:"cache_read_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(encoded, &response); err != nil {
		return autoreview.Review{}, errors.New("invalid auto-mode review response envelope")
	}
	var review autoreview.Review
	if usage := response.Usage; usage != nil && usage.InputTokens >= 0 && usage.OutputTokens >= 0 && usage.CacheReadInputTokens >= 0 {
		if pricing, found := catalog.PriceFor(providers.ProviderAnthropic, policy.AutoModeReviewClaudeModel); found {
			review.CostUSD = catalog.EffectiveInputCost(usage.InputTokens, 0, usage.CacheReadInputTokens, pricing, providers.ProviderAnthropic, catalog.UsageModifiers{}) + catalog.EffectiveOutputCost(usage.InputTokens+usage.CacheReadInputTokens, usage.OutputTokens, pricing, catalog.UsageModifiers{})
			review.CostKnown = true
		}
	}
	if response.StopReason != messagesStopEndTurn {
		return review, fmt.Errorf("%w: response has no complete reply", autoreview.ErrInvalidReply)
	}
	var text strings.Builder
	for _, block := range response.Content {
		if block.Type == messagesTextBlock {
			text.WriteString(block.Text)
		}
	}
	verdicts, err := autoreview.ParseReply(text.String())
	if err != nil {
		return review, err
	}
	review.Verdicts = verdicts
	return review, nil
}
