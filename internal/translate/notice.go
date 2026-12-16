package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/google/uuid"
	"weave-os/router/internal/sse"
)

type NoticeKind string

const (
	NoticeModelSelection        NoticeKind = "model_selection"
	NoticeFundingWarning        NoticeKind = "funding_warning"
	NoticeSlowStart             NoticeKind = "slow_start"
	NoticeSubscriptionReconnect NoticeKind = "subscription_reconnect"
)

type NoticeProvenance string

const NoticeFromRouter NoticeProvenance = "weave_router"

type NoticePresentation string

const (
	NoticeText   NoticePresentation = "text"
	NoticeHidden NoticePresentation = "hidden"
)

type NoticeOutcome string

const (
	NoticeDelivered  NoticeOutcome = "delivered"
	NoticeQueued     NoticeOutcome = "queued"
	NoticeSuppressed NoticeOutcome = "suppressed"
	NoticeDuplicate  NoticeOutcome = "duplicate"
)

type RouterNotice struct {
	ID         string
	Provenance NoticeProvenance
	Kind       NoticeKind
	Text       string
	AttemptID  string
	Model      string
}

func NewRouterNotice(kind NoticeKind, text, model, attemptID string) RouterNotice {
	return RouterNotice{ID: uuid.NewString(), Provenance: NoticeFromRouter, Kind: kind, Text: text, Model: model, AttemptID: attemptID}
}

type NoticeCapabilities struct {
	Format       Format
	Presentation NoticePresentation
	Streaming    bool
	Eager        bool

	PreserveNativeConversationCompletion bool
}

func (c NoticeCapabilities) SupportsNotices() bool {
	if c.Presentation != NoticeText || (!c.Streaming && c.Format != FormatOpenAIResponses) {
		return false
	}
	switch c.Format {
	case FormatAnthropic, FormatOpenAI, FormatOpenAIResponses, FormatGemini:
		return true
	default:
		return false
	}
}

type NoticeSink interface {
	http.ResponseWriter
	http.Flusher
	EmitNotice(RouterNotice) error
	ResetNotices()
	CommitNotice() error
	ArmOutputProgress(func()) bool
	Seal()
	Committed() bool
}

var ErrInvalidNotice = errors.New("router notice requires identity, provenance, kind and text")

type NoticeDelivery struct {
	mu                     sync.Mutex
	ctx                    context.Context
	sink                   NoticeSink
	capabilities           NoticeCapabilities
	pending                []byte
	scanner                sse.Scanner
	queued                 []RouterNotice
	seen                   map[string]struct{}
	terminal               bool
	providerContentStarted bool
	failure                error
	beforeContent          func() (RouterNotice, bool)
	deferred               RouterNotice
	shownModelSelection    string
}

func (d *NoticeDelivery) DeferIfEager(notice RouterNotice) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.capabilities.Eager {
		return false
	}
	d.deferred = notice
	return true
}

func (d *NoticeDelivery) SetBeforeProviderContent(fn func() (RouterNotice, bool)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.beforeContent = fn
}

func NewNoticeDelivery(ctx context.Context, sink NoticeSink, capabilities NoticeCapabilities) *NoticeDelivery {
	return &NoticeDelivery{ctx: ctx, sink: sink, capabilities: capabilities, seen: make(map[string]struct{})}
}

func (d *NoticeDelivery) Header() http.Header { return d.sink.Header() }
func (d *NoticeDelivery) WriteHeader(status int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sink.WriteHeader(status)
}
func (d *NoticeDelivery) Flush() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.pending) == 0 {
		d.sink.Flush()
	}
}
func (d *NoticeDelivery) Deliver(notice RouterNotice) (NoticeOutcome, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.err(); err != nil {
		return NoticeSuppressed, err
	}
	if notice.ID == "" || notice.Provenance != NoticeFromRouter || notice.Kind == "" || notice.Text == "" {
		return NoticeSuppressed, ErrInvalidNotice
	}
	if !d.capabilities.SupportsNotices() || d.terminal || d.providerContentStarted {
		return NoticeSuppressed, nil
	}
	if _, exists := d.seen[notice.ID]; exists {
		return NoticeDuplicate, nil
	}
	d.seen[notice.ID] = struct{}{}
	if len(d.pending) > 0 {
		d.queued = append(d.queued, notice)
		return NoticeQueued, nil
	}
	d.failure = d.emit(notice)
	return NoticeDelivered, d.failure
}
func (d *NoticeDelivery) err() error {
	if d.failure != nil {
		return d.failure
	}
	return d.ctx.Err()
}
func (d *NoticeDelivery) Write(payload []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.err(); err != nil {
		return 0, err
	}
	consumedBytes := len(payload)
	var escaped bytes.Buffer
	json.HTMLEscape(&escaped, payload)
	if !d.capabilities.Streaming {
		d.sink.Header().Set("Content-Type", "application/json")
		_, d.failure = d.sink.Write(escaped.Bytes())
		return consumedBytes, d.failure
	}
	d.pending = append(d.pending, escaped.Bytes()...)
	if sse.StartsJSONBody(d.pending) || len(bytes.TrimSpace(d.pending)) == 0 {
		return consumedBytes, nil
	}
	for {
		event, consumed := d.scanner.Next(d.pending)
		if consumed == 0 {
			break
		}
		providerContent, err := d.beforeEvent(event)
		if err != nil {
			return 0, err
		}
		if _, d.failure = d.sink.Write(d.pending[:consumed]); d.failure != nil {
			return 0, d.failure
		}
		if err := d.afterEvent(event, consumed, providerContent); err != nil {
			return 0, err
		}
	}
	return consumedBytes, nil
}

type nativeJSONPrelude interface {
	PrepareNativeJSON() bool
	FlushError() error
}

func (d *NoticeDelivery) FinalizeNativeJSON(prelude nativeJSONPrelude) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failure != nil || len(d.pending) == 0 {
		return d.failure
	}
	if err := d.ctx.Err(); err != nil {
		return err
	}
	if tail := bytes.TrimSpace(d.pending); len(tail) == 0 || bytes.HasPrefix(tail, []byte(":")) {
		return nil
	}
	sink, ok := d.sink.(*protocolNoticeSink)
	if !ok || !sse.StartsJSONBody(d.pending) || !json.Valid(d.pending) || d.terminal || !prelude.PrepareNativeJSON() {
		return ErrStreamIncomplete
	}
	sink.client.Header().Set("Content-Type", "application/json")
	sink.client.WriteHeader(http.StatusOK)
	_, d.failure = sse.WriteJSONChunk(sink.client, d.pending)
	if d.failure == nil {
		d.failure = prelude.FlushError()
	}
	d.pending = nil
	d.terminal = true
	d.shownModelSelection = ""
	return d.failure
}

func (d *NoticeDelivery) beforeEvent(event []byte) (bool, error) {
	providerContent := noticeProviderContent(d.capabilities.Format, event)
	if providerContent && !d.providerContentStarted && !d.terminal {
		d.failure = d.emitBeforeContent()
	}
	return providerContent, d.failure
}

func (d *NoticeDelivery) afterEvent(event []byte, consumed int, providerContent bool) error {
	if providerContent {
		d.providerContentStarted = true
	}
	if noticeTerminal(d.capabilities.Format, event) {
		d.terminal = true
	}
	if d.failure = d.emitDeferredOnCommit(); d.failure != nil {
		return d.failure
	}
	d.pending = d.pending[consumed:]
	for _, notice := range d.queued {
		if d.terminal || d.providerContentStarted {
			break
		}
		if d.failure = d.emit(notice); d.failure != nil {
			return d.failure
		}
	}
	d.queued = nil
	return nil
}

func (d *NoticeDelivery) emitDeferredOnCommit() error {
	if d.deferred.Text == "" || d.terminal || !d.sink.Committed() {
		return nil
	}
	deferred := d.deferred
	d.deferred = RouterNotice{}
	return d.emitOnce(deferred)
}

func (d *NoticeDelivery) ResetAttempt(retainNotices bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !retainNotices {
		d.sink.ResetNotices()
		d.seen = make(map[string]struct{})
		d.terminal = false
		d.providerContentStarted = false
		d.shownModelSelection = ""
	}
	d.pending = nil
	d.deferred = RouterNotice{}
	d.scanner.Reset()
	for _, notice := range d.queued {
		delete(d.seen, notice.ID)
	}
	d.queued = nil
}

func (d *NoticeDelivery) ShownModelSelection() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.shownModelSelection
}

func (d *NoticeDelivery) ArmOutputProgress(mark func()) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sink.ArmOutputProgress(mark)
}

func (d *NoticeDelivery) Seal() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sink.Seal()
}

func (d *NoticeDelivery) emitBeforeContent() error {
	deferred := d.deferred
	d.deferred = RouterNotice{}
	fn := d.beforeContent
	d.beforeContent = nil
	if !d.capabilities.SupportsNotices() {
		return nil
	}
	if err := d.emitOnce(deferred); err != nil || fn == nil {
		return err
	}
	notice, ok := fn()
	if !ok {
		return nil
	}
	return d.emitOnce(notice)
}

func (d *NoticeDelivery) emitOnce(notice RouterNotice) error {
	if notice.ID == "" || notice.Text == "" {
		return nil
	}
	if _, exists := d.seen[notice.ID]; exists {
		return nil
	}
	d.seen[notice.ID] = struct{}{}
	return d.emit(notice)
}

func (d *NoticeDelivery) emit(notice RouterNotice) error {
	if err := d.sink.EmitNotice(notice); err != nil {
		return err
	}
	if d.capabilities.Eager {
		if err := d.sink.CommitNotice(); err != nil {
			return err
		}
	}
	if notice.Kind == NoticeModelSelection {
		d.shownModelSelection = notice.Text
	}
	return nil
}
