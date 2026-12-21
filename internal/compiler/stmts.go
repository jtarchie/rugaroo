package compiler

import (
	"fmt"
	"slices"
	"strings"
)

// stmtList holds one item per write so marks are indices and moving statements is a slice op, not string surgery.
type stmtList struct {
	items   []string
	scratch []byte
}

// line appends one statement line at indent.
func (s *stmtList) line(indent int, format string, args ...any) {
	b := s.scratch[:0]
	for range indent {
		b = append(b, '\t')
	}
	b = fmt.Appendf(b, format, args...)
	b = append(b, '\n')
	s.items = append(s.items, string(b))
	s.scratch = b
}

// WriteString appends text as it is: an empty write adds no item, so Len() == 0 means nothing was written.
func (s *stmtList) WriteString(t string) {
	if t != "" {
		s.items = append(s.items, t)
	}
}

func (s *stmtList) add(o *stmtList) { s.items = append(s.items, o.items...) }

func (s *stmtList) Len() int { return len(s.items) }

func (s *stmtList) String() string { return strings.Join(s.items, "") }

func (s *stmtList) truncate(mark int) { s.items = s.items[:mark] }

func (s *stmtList) insert(mark int, o *stmtList) { s.items = slices.Insert(s.items, mark, o.items...) }

// emittedSince reports whether anything but //line directives was written after mark.
func (s *stmtList) emittedSince(mark int) bool {
	for _, it := range s.items[mark:] {
		for l := range strings.SplitSeq(it, "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//line ") {
				return true
			}
		}
	}
	return false
}

// hasSuffix reports whether the text written so far ends in suffix.
func (s *stmtList) hasSuffix(suffix string) bool {
	tail := ""
	for i := len(s.items) - 1; i >= 0 && len(tail) < len(suffix); i-- {
		tail = s.items[i] + tail
	}
	return strings.HasSuffix(tail, suffix)
}

// splitDirective leaves a trailing //line directive as its own item so a label can go above it.
func (s *stmtList) splitDirective() bool {
	if len(s.items) == 0 {
		return false
	}
	last := s.items[len(s.items)-1]
	i := strings.LastIndexByte(strings.TrimSuffix(last, "\n"), '\n') + 1
	if !strings.HasPrefix(last[i:], "//line ") {
		return false
	}
	if i > 0 {
		s.items[len(s.items)-1] = last[:i]
		s.items = append(s.items, last[i:])
	}
	return true
}
