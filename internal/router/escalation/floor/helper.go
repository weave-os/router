package floor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"hash"
	"time"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/escalation"
	"weave-os/router/internal/router/llmescalation"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
)

const (
	xgbTimeout            = 500 * time.Millisecond
	HistoryMaxBytes       = 1024 * 1024
	llmBookkeepingTimeout = 100 * time.Millisecond
	llmPinTier            = "escalation_switchyard_llm_v1"
	qwenPinTier           = "escalation_llm_escalation"
	xgbPinTier            = "escalation_xgb"
)

var errHistoryTooLarge = errors.New("escalation history exceeds max bytes")

type boundedHashWriter struct {
	hash     hash.Hash
	n        int
	limit    int
	pending  byte
	hasByte  bool
}

func (w *boundedHashWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	origLen := len(p)
	if w.hasByte {
		if w.n+1 > w.limit {
			return 0, errHistoryTooLarge
		}
		w.n++
		if _, err := w.hash.Write([]byte{w.pending}); err != nil {
			return 0, err
		}
		w.hasByte = false
	}
	if len(p) > 1 {
		body := p[:len(p)-1]
		if w.n+len(body) > w.limit {
			return 0, errHistoryTooLarge
		}
		w.n += len(body)
		if _, err := w.hash.Write(body); err != nil {
			return 0, err
		}
	}
	w.pending = p[len(p)-1]
	w.hasByte = true
	return origLen, nil
}

func hashJSONWithinLimit(v any, limit int) ([32]byte, error) {
	var sum [32]byte
	hw := &boundedHashWriter{hash: sha256.New(), limit: limit}
	enc := json.NewEncoder(hw)
	if err := enc.Encode(v); err != nil {
		return sum, err
	}
	// Match json.Marshal byte-for-byte: omit the trailing '\n' added by Encode.
	if hw.hasByte && hw.pending != '\n' {
		if hw.n+1 > hw.limit {
			return sum, errHistoryTooLarge
		}
		hw.n++
		_, _ = hw.hash.Write([]byte{hw.pending})
	}
	hw.hash.Sum(sum[:0])
	return sum, nil
}

type JudgeRecorder func(ctx context.Context, installationID, requestID string, mode llmescalation.Mode, job llmescalation.Job, judgment llmescalation.Judgment, failure llmescalation.FailureCode)

type Helper struct {
	store                   escalation.Store
	observer                escalation.Observer
	llmStore                llmescalation.Store
	llmJudge                llmescalation.Judge
	qwenJudge               llmescalation.Judge
	slots                   chan struct{}
	shadowSlots             chan struct{}
	shadowDefault           flags.EscalationClassifier
	switchyardActiveEnabled bool
	recordJudge             JudgeRecorder
	redactReason            func(string) string
}

func New(recordJudge JudgeRecorder, redactReason func(string) string) *Helper {
	return &Helper{recordJudge: recordJudge, redactReason: redactReason}
}

func (h *Helper) WithXGB(store escalation.Store, observer escalation.Observer) {
	h.store = store
	h.observer = observer
}

func (h *Helper) WithLLM(store llmescalation.Store, judge llmescalation.Judge) {
	h.llmStore = store
	h.llmJudge = judge
	h.slots = make(chan struct{}, llmescalation.MaxWorkers)
	h.shadowSlots = make(chan struct{}, llmescalation.MaxShadowWorkers)
}

func (h *Helper) WithQwen(judge llmescalation.Judge) {
	h.qwenJudge = judge
	if h.slots == nil {
		h.slots = make(chan struct{}, llmescalation.MaxWorkers)
		h.shadowSlots = make(chan struct{}, llmescalation.MaxShadowWorkers)
	}
}

func (h *Helper) WithShadowDefault(classifier flags.EscalationClassifier) {
	h.shadowDefault = classifier
}

func (h *Helper) WithSwitchyardActive(enabled bool) {
	h.switchyardActiveEnabled = enabled
}

func (h *Helper) selection(ctx context.Context) flags.EscalationConfig {
	return flags.EscalationWithDeploymentShadow(ctx, h.shadowDefault)
}

type Facts struct {
	Strategy            router.Strategy
	InstallationID      uuid.UUID
	SessionKey          [sessionpin.SessionKeyLen]byte
	TurnType            turntype.TurnType
	Envelope            *translate.RequestEnvelope
	NativeResponsesBody []byte
	NativeResponses     bool
	APIKeyID            string
	CredentialIdentity  string
	ExcludedProviders   []string
	CodexClient         bool
	RetainReason        bool
}

type Turn struct {
	xgb *xgbTurn
	llm *llmTurn
}

func (h *Helper) Begin(ctx context.Context, facts Facts, req router.Request) *Turn {
	xgb := h.beginXGB(ctx, facts, req)
	llm := h.beginLLM(ctx, facts, req)
	if xgb == nil && llm == nil {
		return nil
	}
	return &Turn{xgb: xgb, llm: llm}
}

func (t *Turn) Apply(req *router.Request) {
	if t == nil {
		return
	}
	if t.xgb != nil {
		req.Escalation = t.xgb.constraint()
	}
	if t.llm != nil && t.llm.active {
		req.Escalation = t.llm.constraint()
	}
}

func (t *Turn) PinTier() string {
	if t == nil || t.llm == nil || !t.llm.active {
		return xgbPinTier
	}
	if t.llm.session.Config.EffectiveClassifier() == flags.EscalationClassifierLLM {
		return qwenPinTier
	}
	return llmPinTier
}

func (t *Turn) HasXGB() bool { return t != nil && t.xgb != nil }

func (t *Turn) HasLLM() bool { return t != nil && t.llm != nil }

func (t *Turn) LLMActive() bool { return t.HasLLM() && t.llm.active }

func (t *Turn) LLMApplied() bool { return t.HasLLM() && t.llm.applied }

func (t *Turn) Ordinal() int64 {
	if !t.HasXGB() {
		return 0
	}
	return t.xgb.session.Ordinal
}

func RoutingApplied(decision router.Decision) bool {
	if decision.Metadata == nil || decision.Metadata.Escalation == nil {
		return false
	}
	intervention := decision.Metadata.Escalation
	return intervention.Constrained
}

type Committed struct {
	ShadowMarked bool
	Scope        [32]byte
	Ordinal      int64
}

type Completion struct {
	Turn         *Turn
	Committed    Committed
	ProxyErr     error
	Body         []byte
	Truncated    bool
	Format       translate.EscalationResponseFormat
	ServedTarget bool
}

func (h *Helper) Complete(ctx context.Context, completion Completion) {
	h.recordXGBOutcome(ctx, completion)
	h.completeLLM(ctx, completion)
}
