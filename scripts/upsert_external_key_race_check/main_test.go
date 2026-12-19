package main

import (
	"errors"
	"testing"
)

// fakeRows is a keyLister whose iteration can end either cleanly or with a
// deferred terminal error, matching pgx's Rows contract.
type fakeRows struct {
	rows        int
	nextCalled  int
	scanErr     error
	terminal    error
	closed      bool
	rowsPrinted int
}

func (f *fakeRows) Next() bool {
	if f.nextCalled >= f.rows {
		return false
	}
	f.nextCalled++
	return true
}

func (f *fakeRows) Scan(dest ...any) error {
	if f.scanErr != nil {
		return f.scanErr
	}
	*(dest[0].(*string)) = "0b6f8a10-0000-0000-0000-000000000000"
	*(dest[1].(*string)) = "sk-ant-r"
	*(dest[2].(*bool)) = true
	f.rowsPrinted++
	return nil
}

func (f *fakeRows) Err() error { return f.terminal }
func (f *fakeRows) Close()     { f.closed = true }

// A stream that dies mid-iteration must surface the terminal error instead of
// looking like a complete listing.
func TestPrintExternalKeysReturnsTerminalError(t *testing.T) {
	terminalErr := errors.New("FATAL: terminating connection due to administrator command (SQLSTATE 57P01)")
	rows := &fakeRows{rows: 3, terminal: terminalErr}

	err := printExternalKeys(rows)

	if !errors.Is(err, terminalErr) {
		t.Fatalf("got %v, want %v", err, terminalErr)
	}
	if !rows.closed {
		t.Fatal("rows were not closed")
	}
}

func TestPrintExternalKeysCleanEnd(t *testing.T) {
	rows := &fakeRows{rows: 2}

	if err := printExternalKeys(rows); err != nil {
		t.Fatalf("unexpected error on clean end: %v", err)
	}
	if rows.rowsPrinted != 2 {
		t.Fatalf("printed %d rows, want 2", rows.rowsPrinted)
	}
	if !rows.closed {
		t.Fatal("rows were not closed")
	}
}

func TestPrintExternalKeysScanError(t *testing.T) {
	scanErr := errors.New("scan: invalid destination")
	rows := &fakeRows{rows: 2, scanErr: scanErr}

	if err := printExternalKeys(rows); !errors.Is(err, scanErr) {
		t.Fatalf("got %v, want %v", err, scanErr)
	}
}
