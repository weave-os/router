package conversation

import (
	"context"
	"time"

	"weave-os/router/internal/feedback"
	"weave-os/router/internal/router/handover"
)

type FirstRoutedPromptClaimer interface {
	ClaimFirstRoutedPrompt(ctx context.Context, apiKeyID string) (bool, error)
}

type Lifecycle struct {
	compaction               *CompactionTracker
	summarizer               handover.Summarizer
	routerFeedback           feedback.RouterFeedbackStore
	piHandoffSecret          []byte
	feedbackLinks            *feedback.Links
	firstRoutedPromptClaimer FirstRoutedPromptClaimer
}

type Config struct {
	Summarizer               handover.Summarizer
	RouterFeedbackStore      feedback.RouterFeedbackStore
	FeedbackLinks            *feedback.Links
	PiHandoffSecret          string
	FirstRoutedPromptClaimer FirstRoutedPromptClaimer
}

func (l *Lifecycle) Configure(cfg Config) {
	l.summarizer = cfg.Summarizer
	l.routerFeedback = cfg.RouterFeedbackStore
	l.feedbackLinks = cfg.FeedbackLinks
	l.firstRoutedPromptClaimer = cfg.FirstRoutedPromptClaimer
	if len(cfg.PiHandoffSecret) >= 32 {
		l.piHandoffSecret = []byte(cfg.PiHandoffSecret)
	}
}

func NewLifecycle() *Lifecycle {
	return &Lifecycle{compaction: NewCompactionTracker()}
}

func (l *Lifecycle) Compaction() *CompactionTracker {
	if l == nil {
		return nil
	}
	return l.compaction
}

func (l *Lifecycle) Summarizer() handover.Summarizer {
	if l == nil {
		return nil
	}
	return l.summarizer
}

func (l *Lifecycle) SetSummarizer(summarizer handover.Summarizer) {
	l.summarizer = summarizer
}

func (l *Lifecycle) RouterFeedbackStore() feedback.RouterFeedbackStore {
	if l == nil {
		return nil
	}
	return l.routerFeedback
}

func (l *Lifecycle) SetRouterFeedbackStore(store feedback.RouterFeedbackStore) {
	l.routerFeedback = store
}

func (l *Lifecycle) PiHandoff(now func() time.Time) PiHandoff {
	if l == nil {
		return PiHandoff{Now: now}
	}
	return PiHandoff{Secret: l.piHandoffSecret, Now: now}
}

func (l *Lifecycle) SetPiHandoffSecret(secret []byte) {
	l.piHandoffSecret = secret
}

func (l *Lifecycle) FeedbackLinks() *feedback.Links {
	if l == nil {
		return nil
	}
	return l.feedbackLinks
}

func (l *Lifecycle) SetFeedbackLinks(links *feedback.Links) {
	l.feedbackLinks = links
}

func (l *Lifecycle) FirstRoutedPromptClaimer() FirstRoutedPromptClaimer {
	if l == nil {
		return nil
	}
	return l.firstRoutedPromptClaimer
}

func (l *Lifecycle) SetFirstRoutedPromptClaimer(claimer FirstRoutedPromptClaimer) {
	l.firstRoutedPromptClaimer = claimer
}
