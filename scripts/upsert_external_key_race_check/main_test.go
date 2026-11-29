package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeExternalKeyRow struct {
	id      string
	prefix  string
	active  bool
	created time.Time
}

type fakeExternalKeyRows struct {
	items       []fakeExternalKeyRow
	index       int
	current     int
	terminalErr error
	scanErr     error
	closed      bool
}

func (r *fakeExternalKeyRows) Next() bool {
	if r.index >= len(r.items) {
		return false
	}
	r.current = r.index
	r.index++
	return true
}

func (r *fakeExternalKeyRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if len(dest) != 4 {
		return errors.New("unexpected destination count")
	}
	row := r.items[r.current]
	id, idOK := dest[0].(*string)
	prefix, prefixOK := dest[1].(*string)
	active, activeOK := dest[2].(*bool)
	created, createdOK := dest[3].(*time.Time)
	if !idOK || !prefixOK || !activeOK || !createdOK {
		return errors.New("unexpected scan destination types")
	}
	*id = row.id
	*prefix = row.prefix
	*active = row.active
	*created = row.created
	return nil
}

func (r *fakeExternalKeyRows) Err() error { return r.terminalErr }
func (r *fakeExternalKeyRows) Close()     { r.closed = true }

func TestPrintExternalKeyRowsReturnsTerminalIterationError(t *testing.T) {
	terminalErr := errors.New("connection terminated while iterating")
	rows := &fakeExternalKeyRows{
		items: []fakeExternalKeyRow{{
			id:      "synthetic-key-id",
			prefix:  "sk-test",
			active:  true,
			created: time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC),
		}},
		terminalErr: terminalErr,
	}
	var output bytes.Buffer

	err := printExternalKeyRows(&output, rows)
	if !errors.Is(err, terminalErr) {
		t.Fatalf("expected terminal iteration error to be returned, got %v", err)
	}
	if !strings.Contains(output.String(), "id=synthetic-key-id") {
		t.Fatalf("expected the successfully scanned row to be printed, got %q", output.String())
	}
	if !rows.closed {
		t.Fatal("expected rows to be closed after iteration error")
	}
}

func TestPrintExternalKeyRowsAcceptsCleanIteration(t *testing.T) {
	rows := &fakeExternalKeyRows{
		items: []fakeExternalKeyRow{{
			id:      "synthetic-key-id",
			prefix:  "sk-test",
			active:  false,
			created: time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC),
		}},
	}
	var output bytes.Buffer

	if err := printExternalKeyRows(&output, rows); err != nil {
		t.Fatalf("expected clean iteration, got %v", err)
	}
	if !strings.Contains(output.String(), "active=false") {
		t.Fatalf("expected row details to be printed, got %q", output.String())
	}
	if !rows.closed {
		t.Fatal("expected rows to be closed after clean iteration")
	}
}

func TestPrintExternalKeyRowsReturnsScanError(t *testing.T) {
	scanErr := errors.New("synthetic scan failure")
	rows := &fakeExternalKeyRows{
		items:   []fakeExternalKeyRow{{id: "synthetic-key-id"}},
		scanErr: scanErr,
	}

	err := printExternalKeyRows(&bytes.Buffer{}, rows)
	if !errors.Is(err, scanErr) {
		t.Fatalf("expected scan error to be returned, got %v", err)
	}
	if !rows.closed {
		t.Fatal("expected rows to be closed after scan error")
	}
}

type failingExternalKeyWriter struct {
	err error
}

func (w failingExternalKeyWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestPrintExternalKeyRowsReturnsWriterError(t *testing.T) {
	writeErr := errors.New("synthetic output failure")
	rows := &fakeExternalKeyRows{
		items: []fakeExternalKeyRow{{
			id:      "synthetic-key-id",
			prefix:  "sk-test",
			active:  true,
			created: time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC),
		}},
	}

	err := printExternalKeyRows(failingExternalKeyWriter{err: writeErr}, rows)
	if !errors.Is(err, writeErr) {
		t.Fatalf("expected writer error to be returned, got %v", err)
	}
	if !rows.closed {
		t.Fatal("expected rows to be closed after writer error")
	}
}
