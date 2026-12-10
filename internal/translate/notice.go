package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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

var ErrJSONFinalAfterCommit = errors.New("translate: cannot deliver a JSON response after SSE was committed")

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
	d.failure = nil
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

func (d *NoticeDelivery) Finalize() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.err(); err != nil {
		return err
	}
	if len(d.pending) == 0 || d.terminal {
		return nil
	}
	if json.Valid(bytes.TrimSpace(d.pending)) {
		pending := d.pending
		d.pending = nil
		d.scanner.Reset()
		if writer, ok := d.sink.(interface{ WriteJSONFinal([]byte) error }); ok {
			d.failure = writer.WriteJSONFinal(pending)
		} else {
			_, d.failure = d.sink.Write(pending)
		}
		if d.failure == nil {
			d.terminal = true
		}
		return d.failure
	}
	pendingLen := len(d.pending)
	event, ok := finalSSEEvent(d.pending)
	if !ok {
		d.pending = nil
		d.scanner.Reset()
		d.failure = ErrStreamIncomplete
		return d.failure
	}
	providerContent, err := d.beforeEvent(event)
	if err != nil {
		d.failure = err
		return err
	}
	record := append(event, '\n', '\n')
	n, writeErr := d.sink.Write(record)
	d.failure = writeErr
	if d.failure == nil && n != len(record) {
		d.failure = io.ErrShortWrite
	}
	if d.failure == nil {
		d.failure = d.afterEvent(event, pendingLen, providerContent)
	}
	d.scanner.Reset()
	return d.failure
}

func finalSSEEvent(pending []byte) ([]byte, bool) {
	end := len(pending)
	for end > 0 {
		if end >= 2 && pending[end-2] == '\r' && pending[end-1] == '\n' {
			end -= 2
			continue
		}
		if pending[end-1] == '\n' {
			end--
			continue
		}
		break
	}
	event := pending[:end]
	if len(event) == 0 || event[len(event)-1] == '\r' {
		return nil, false
	}
	probe := append(append([]byte(nil), event...), '\n', '\n')
	parsed, consumed := sse.SplitNext(probe)
	if consumed != len(probe) || !validSSEEvent(parsed) {
		return nil, false
	}
	return event, true
}

func validSSEEvent(event []byte) bool {
	var payload []byte
	hasData := false
	for _, line := range bytes.Split(event, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		switch {
		case bytes.HasPrefix(line, []byte("event:")),
			bytes.HasPrefix(line, []byte("id:")),
			bytes.HasPrefix(line, []byte("retry:")):
		case bytes.HasPrefix(line, []byte("data:")):
			value := line[len("data:"):]
			if len(value) > 0 && value[0] == ' ' {
				value = value[1:]
			}
			if hasData {
				payload = append(payload, '\n')
			}
			payload = append(payload, value...)
			hasData = true
		default:
			return false
		}
	}
	if !hasData {
		return false
	}
	trimmed := bytes.TrimSpace(payload)
	return json.Valid(trimmed) || bytes.Equal(trimmed, []byte("[DONE]"))
}
