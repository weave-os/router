package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"

	"weave-os/router/internal/routingpolicy"
)

type sessionID struct {
	Installation string
	Session      string
	Role         string
}

type loggedSession struct {
	id        sessionID
	firstLine int
	records   []routingpolicy.SwitchShadowRecord
}

func (s loggedSession) turns() []routingpolicy.SwitchReplayTurn {
	turns := make([]routingpolicy.SwitchReplayTurn, len(s.records))
	for i, record := range s.records {
		turns[i] = record.Turn()
	}
	return turns
}

type recordPosition struct{ session, record int }

type shadowLog struct {
	sessions     []loggedSession
	inputSHA256  string
	sideRequests int
	duplicates   int
	otherLines   int
}

func readShadowLog(input io.Reader) (shadowLog, error) {
	var log shadowLog
	hash := sha256.New()
	reader := bufio.NewReader(io.TeeReader(input, hash))
	position := make(map[sessionID]int)
	requests := make(map[string]recordPosition)
	for number := 1; ; number++ {
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return shadowLog{}, fmt.Errorf("read line %d: %w", number, readErr)
		}
		if line = bytes.TrimSpace(line); len(line) > 0 {
			record, isShadow, err := routingpolicy.ParseSwitchShadow(line)
			if err != nil {
				return shadowLog{}, fmt.Errorf("line %d: %w", number, err)
			}
			log.add(number, record, isShadow, position, requests)
		}
		if readErr != nil {
			break
		}
	}
	for _, session := range log.sessions {
		slices.SortStableFunc(session.records, func(a, b routingpolicy.SwitchShadowRecord) int { return a.Time.Compare(b.Time) })
	}
	log.inputSHA256 = hex.EncodeToString(hash.Sum(nil))
	return log, nil
}

func (l *shadowLog) add(number int, record routingpolicy.SwitchShadowRecord, isShadow bool, position map[sessionID]int, requests map[string]recordPosition) {
	if !isShadow {
		l.otherLines++
		return
	}
	if record.SideRequest {
		l.sideRequests++
		return
	}
	if earlier, seen := requests[record.RequestID]; seen && record.RequestID != "" {
		l.duplicates++
		l.keepFinalSelection(earlier, record)
		return
	}
	id := sessionID{Installation: record.InstallationID, Session: record.SessionKey, Role: record.Role}
	at, known := position[id]
	if !known {
		at = len(l.sessions)
		position[id] = at
		l.sessions = append(l.sessions, loggedSession{id: id, firstLine: number})
	}
	requests[record.RequestID] = recordPosition{session: at, record: len(l.sessions[at].records)}
	l.sessions[at].records = append(l.sessions[at].records, record)
}

func (l *shadowLog) keepFinalSelection(at recordPosition, rerouted routingpolicy.SwitchShadowRecord) {
	if kept := &l.sessions[at.session].records[at.record]; rerouted.Time.After(kept.Time) {
		*kept = rerouted
	}
}
