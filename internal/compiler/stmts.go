package compiler

import (
	"go/ast"
	"slices"
	"strings"
)

// stmtList holds one item per write so marks are indices and moving statements is a slice op, not string surgery.
type stmtList struct {
	items  []stmtItem
	parent *stmtList // a body is always its parent's last item while open, so rendering in tree order is write order
}

// stmtItem is a line of Go text, and for an opener the statements up to its closer, which the parent holds next.
type stmtItem struct {
	text string
	body *stmtList
	node ast.Stmt // the line as a statement, when it was built as one
}

// push returns the list the next line goes to, so the brace structure codegen writes as text becomes the tree.
func (s *stmtList) push(text string) *stmtList {
	low, net := braceDepth(text)
	for i := low; i < 0 && s.parent != nil; i++ {
		s = s.parent
	}
	s.items = append(s.items, stmtItem{text: text})
	if net-low > 1 {
		panic("rugaroo: one write opened two blocks: " + text)
	}
	if net > low {
		body := &stmtList{parent: s}
		s.items[len(s.items)-1].body = body
		return body
	}
	return s
}

// braceDepth is the lowest and the final brace depth across Go text, outside literals and comments.
func braceDepth(text string) (low, net int) {
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '{':
			net++
		case '}':
			net--
			low = min(low, net)
		case '"', '\'', '`':
			for i++; i < len(text) && text[i] != c; i++ {
				if text[i] == '\\' && c != '`' {
					i++
				}
			}
		case '/':
			if i+1 < len(text) && text[i+1] == '/' {
				for i < len(text) && text[i] != '\n' {
					i++
				}
			}
		}
	}
	return low, net
}

// WriteString appends text as it is: an empty write adds no item, so Len() == 0 means nothing was written.
func (s *stmtList) WriteString(t string) {
	if t != "" {
		s.items = append(s.items, stmtItem{text: t})
	}
}

func (s *stmtList) add(o *stmtList) { s.items = append(s.items, o.items...) }

// adopt appends the tree cur is in and returns where writing goes on: cur, when a block it is in is still open.
func (s *stmtList) adopt(cur *stmtList) *stmtList {
	root := cur.root()
	s.add(root)
	if cur == root {
		return s
	}
	l := cur
	for l.parent != root {
		l = l.parent
	}
	l.parent = s
	return cur
}

func (s *stmtList) Len() int { return len(s.items) }

// String is the whole body from its root: a probe may leave a block open, and what it emitted still counts.
func (s *stmtList) String() string {
	var b strings.Builder
	s.root().render(&b)
	return b.String()
}

func (s *stmtList) root() *stmtList {
	for s.parent != nil {
		s = s.parent
	}
	return s
}

func (s *stmtList) render(b *strings.Builder) {
	for _, it := range s.items {
		b.WriteString(it.text)
		if it.body != nil {
			it.body.render(b)
		}
	}
}

func (s *stmtList) truncate(mark int) { s.items = s.items[:mark] }

func (s *stmtList) insert(mark int, o *stmtList) { s.items = slices.Insert(s.items, mark, o.items...) }

// emittedSince reports whether anything but //line directives was written after mark.
func (s *stmtList) emittedSince(mark int) bool {
	for _, it := range s.items[mark:] {
		if it.body != nil {
			return true
		}
		for l := range strings.SplitSeq(it.text, "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//line ") {
				return true
			}
		}
	}
	return false
}

// hasSuffix reports whether the text written so far ends in suffix, reading back through the openers above.
func (s *stmtList) hasSuffix(suffix string) bool {
	tail, from := "", s
	for l := s; l != nil && len(tail) < len(suffix); from, l = l, l.parent {
		for i := len(l.items) - 1; i >= 0 && len(tail) < len(suffix); i-- {
			if it := l.items[i]; it.body != nil && it.body != from { // the opener of from is read without from again
				tail = it.body.String() + tail
			}
			tail = l.items[i].text + tail
		}
	}
	return strings.HasSuffix(tail, suffix)
}

// splitDirective leaves a trailing //line directive as its own item so a label can go above it.
func (s *stmtList) splitDirective() bool {
	if len(s.items) == 0 || s.items[len(s.items)-1].body != nil {
		return false
	}
	last := s.items[len(s.items)-1].text
	i := strings.LastIndexByte(strings.TrimSuffix(last, "\n"), '\n') + 1
	if !strings.HasPrefix(last[i:], "//line ") {
		return false
	}
	if i > 0 {
		s.items[len(s.items)-1].text = last[:i]
		s.items = append(s.items, stmtItem{text: last[i:]})
	}
	return true
}

// balanced panics when gen left a block open: a mismatched open/close would put later statements in the wrong body.
func (f *fctx) balanced() {
	if f.buf.parent != nil && f.probeDepth == 0 {
		panic("rugaroo: codegen left a block open: " + f.buf.parent.items[len(f.buf.parent.items)-1].text)
	}
}
