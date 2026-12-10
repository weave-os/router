package translate

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"hash"

	"github.com/tidwall/gjson"
)

var (
	errResponsesTextConflict = errors.New("upstream Responses text snapshot differs from emitted text")
	errResponsesTextOrder    = errors.New("upstream Responses text arrived after later output")
)

type responsesTextPosition struct {
	item int
	part int
}

func (p responsesTextPosition) before(other responsesTextPosition) bool {
	return p.item < other.item || (p.item == other.item && p.part < other.part)
}

type responsesEmittedText struct {
	digest hash.Hash
	size   int
}

type responsesTextItemProgress struct {
	parts    map[int]*responsesEmittedText
	lastPart int
}

type responsesTextProgress struct {
	items   map[int]*responsesTextItemProgress
	last    responsesTextPosition
	scratch []byte
}

func (s *responsesTextProgress) advanceItem(item int) {
	if item > s.last.item {
		s.last = responsesTextPosition{item: item}
	}
}

func (s *responsesTextProgress) emit(p responsesTextPosition, text string, write func(responsesTextPosition, string) error) error {
	if text == "" {
		return nil
	}
	if p.before(s.last) {
		return errResponsesTextOrder
	}
	if err := write(p, text); err != nil {
		return err
	}
	part := s.recordPart(p)
	s.hashText(part.digest, text)
	part.size += len(text)
	s.last = p
	return nil
}

func (s *responsesTextProgress) hashText(digest hash.Hash, text string) {
	if s.scratch == nil {
		s.scratch = make([]byte, 4<<10)
	}
	for len(text) > 0 {
		n := copy(s.scratch, text)
		_, _ = digest.Write(s.scratch[:n])
		text = text[n:]
	}
}

func (s *responsesTextProgress) recordPart(p responsesTextPosition) *responsesEmittedText {
	if s.items == nil {
		s.items = make(map[int]*responsesTextItemProgress)
	}
	item := s.items[p.item]
	if item == nil {
		item = &responsesTextItemProgress{parts: make(map[int]*responsesEmittedText)}
		s.items[p.item] = item
	}
	part := item.parts[p.part]
	if part == nil {
		part = &responsesEmittedText{digest: sha256.New()}
		item.parts[p.part] = part
		item.lastPart = max(item.lastPart, p.part)
	}
	return part
}

func (s *responsesTextProgress) emittedPart(p responsesTextPosition) *responsesEmittedText {
	if item := s.items[p.item]; item != nil {
		return item.parts[p.part]
	}
	return nil
}

func (s *responsesTextProgress) reconcile(p responsesTextPosition, snapshot gjson.Result, write func(responsesTextPosition, string) error) error {
	part := s.emittedPart(p)
	if snapshot.Type != gjson.String {
		if part != nil {
			return errResponsesTextConflict
		}
		return nil
	}
	text := snapshot.Str
	if part != nil {
		if !s.matchesPrefix(part, text) {
			return errResponsesTextConflict
		}
		text = text[part.size:]
	}
	return s.emit(p, text, write)
}

func (s *responsesTextProgress) reconcileItem(index int, item gjson.Result, write func(responsesTextPosition, string) error) error {
	content := item.Get("content")
	if !content.IsArray() {
		return nil
	}
	parts := content.Array()
	tracked := s.items[index]
	if tracked != nil && tracked.lastPart >= len(parts) {
		return errResponsesTextConflict
	}
	for partIndex, part := range parts {
		p := responsesTextPosition{item: index, part: partIndex}
		text := part.Get("text")
		if responsesContentType(part.Get("type").String()) != responsesOutputText || text.Type != gjson.String {
			if tracked != nil && tracked.parts[partIndex] != nil {
				return errResponsesTextConflict
			}
			continue
		}
		if err := s.reconcile(p, text, write); err != nil {
			return err
		}
	}
	return nil
}

func (s *responsesTextProgress) matchesPrefix(part *responsesEmittedText, text string) bool {
	if len(text) < part.size {
		return false
	}
	snapshot := sha256.New()
	s.hashText(snapshot, text[:part.size])
	var want, emitted [sha256.Size]byte
	return bytes.Equal(snapshot.Sum(want[:0]), part.digest.Sum(emitted[:0]))
}

func responsesPositionFromEvent(data []byte) responsesTextPosition {
	return responsesTextPosition{item: int(gjson.GetBytes(data, "output_index").Int()), part: int(gjson.GetBytes(data, "content_index").Int())}
}

func responsesCheckpointText(data []byte) gjson.Result {
	if responsesEventType(gjson.GetBytes(data, "type").String()) == responsesOutputTextDone {
		return gjson.GetBytes(data, "text")
	}
	part := gjson.GetBytes(data, "part")
	if responsesContentType(part.Get("type").String()) == responsesOutputText {
		return part.Get("text")
	}
	return gjson.Result{}
}

func isResponsesTextIntegrityError(err error) bool {
	return errors.Is(err, errResponsesTextConflict) || errors.Is(err, errResponsesTextOrder)
}
