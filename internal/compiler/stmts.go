package compiler

import (
	"bytes"
	"go/ast"
	"slices"
	"strings"
)

// stmtList holds one item per write so marks are indices and moving statements is a slice op, not string surgery.
type stmtList struct {
	items  []stmtItem
	parent *stmtList // a body is always its parent's last item while open, so rendering in tree order is write order
}

// stmtItem is a statement node, rendered only when read, or raw text (a //line); an opener also holds its block.
type stmtItem struct {
	text   string
	body   *stmtList
	node   ast.Stmt
	ext    *itemExt // nil for a line that closes no block and has no note, which is most of them
	indent int
}

type itemExt struct {
	segs   []stmtSeg
	one    [1]stmtSeg // segs' first backing: most blocks have one closer
	closer string     // the text a func-literal opener's node says closes it, once rendered
	note   string     // a trailing // comment on the line
}

func (it *stmtItem) extra() *itemExt {
	if it.ext == nil {
		it.ext = &itemExt{}
	}
	return it.ext
}

func (it *stmtItem) segsOf() []stmtSeg {
	if it.ext == nil {
		return nil
	}
	return it.ext.segs
}

func (it *stmtItem) noteOf() string {
	if it.ext == nil {
		return ""
	}
	return it.ext.note
}

func (it *stmtItem) closerOf() string {
	if it.ext == nil {
		return ""
	}
	return it.ext.closer
}

type segKind uint8

const (
	segClose segKind = iota
	segElse
	segElseIf
)

// stmtSeg is a closer of an item's block (`}`, `} else {`, `}()`) and the body it opens next, if any.
type stmtSeg struct {
	text   string // rendered once read
	body   *stmtList
	node   ast.Stmt // an } else if's if
	indent int
	kind   segKind
}

// pushNode appends statement n at indent, and returns the list the next statement goes to: its block when it opens one.
func (s *stmtList) pushNode(n ast.Stmt, indent int, note string) *stmtList {
	s.items = append(s.items, stmtItem{node: n, indent: indent})
	if note != "" {
		s.items[len(s.items)-1].ext = &itemExt{note: note}
	}
	if !opens(n) {
		return s
	}
	body := &stmtList{parent: s}
	s.items[len(s.items)-1].body = body
	return body
}

// pushSeg ends the block s is, with a closer of kind, and returns the list the next statement goes to.
func (s *stmtList) pushSeg(kind segKind, n ast.Stmt, indent int) *stmtList {
	p := s.parent
	seg := stmtSeg{kind: kind, node: n, indent: indent}
	if kind != segClose {
		seg.body = &stmtList{parent: p}
	}
	x := p.items[len(p.items)-1].extra()
	if x.segs == nil {
		x.segs = x.one[:0]
	}
	x.segs = append(x.segs, seg)
	if seg.body != nil {
		return seg.body
	}
	return p
}

// opens reports whether n's line opens a block: a block statement's header, or a statement holding an open func literal.
func opens(n ast.Stmt) bool {
	switch n := n.(type) {
	case *ast.IfStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.ForStmt, *ast.RangeStmt, *ast.BlockStmt:
		return true
	case *ast.AssignStmt:
		return slices.ContainsFunc(n.Lhs, holdsOpen) || slices.ContainsFunc(n.Rhs, holdsOpen)
	case *ast.ExprStmt:
		return holdsOpen(n.X)
	case *ast.ReturnStmt:
		return slices.ContainsFunc(n.Results, holdsOpen)
	case *ast.DeferStmt:
		return holdsOpen(n.Call)
	case *ast.GoStmt:
		return holdsOpen(n.Call)
	}
	return false
}

// holdsOpen: x holds a func literal whose body the statements written after it fill.
func holdsOpen(x ast.Expr) bool {
	switch x := x.(type) {
	case *ast.FuncLit:
		return x.Body == openBody
	case *ast.CallExpr:
		return holdsOpen(x.Fun) || slices.ContainsFunc(x.Args, holdsOpen)
	case *ast.UnaryExpr:
		return holdsOpen(x.X)
	case *ast.SelectorExpr:
		return holdsOpen(x.X)
	case *ast.ParenExpr:
		return holdsOpen(x.X)
	case *ast.StarExpr:
		return holdsOpen(x.X)
	case *ast.TypeAssertExpr:
		return holdsOpen(x.X)
	case *ast.IndexExpr:
		return holdsOpen(x.X) || holdsOpen(x.Index)
	case *ast.BinaryExpr:
		return holdsOpen(x.X) || holdsOpen(x.Y)
	case *ast.KeyValueExpr:
		return holdsOpen(x.Key) || holdsOpen(x.Value)
	case *ast.CompositeLit:
		return slices.ContainsFunc(x.Elts, holdsOpen)
	case *ast.IndexListExpr:
		return holdsOpen(x.X)
	case *ast.SliceExpr:
		return holdsOpen(x.X) || holdsOpen(x.Low) || holdsOpen(x.High)
	}
	return false
}

// textOf is the item's line as codegen writes it, rendered from its node the first time it is read.
func (it *stmtItem) textOf() string {
	if it.text == "" && it.node != nil {
		b := renderStmt(append(make([]byte, 0, 64), tabs(it.indent)...), it.node)
		if i := bytes.IndexByte(b, 0); i >= 0 {
			line, closer := string(b[:i]), string(b[i+1:])
			if note := it.noteOf(); note != "" {
				line += " // " + note
			}
			it.text = line + "\n"
			it.extra().closer = closer
			return it.text
		}
		it.text = string(it.writeNote(b))
	}
	return it.text
}

func (it *stmtItem) writeNote(b []byte) []byte {
	if note := it.noteOf(); note != "" {
		b = append(b, " // "...)
		b = append(b, note...)
	}
	return append(b, '\n')
}

// writeTo writes the item's line to b; a line no later read needs is not kept on the item.
func (it *stmtItem) writeTo(b []byte) []byte {
	if it.text != "" || it.node == nil || it.body != nil { // an opener's closer comes from its cached rendering
		return append(b, it.textOf()...)
	}
	at := len(b)
	b = renderStmt(append(b, tabs(it.indent)...), it.node)
	if bytes.IndexByte(b[at:], 0) >= 0 {
		panic("rugaroo: a statement holding an open func literal opened no block: " + string(b[at:]))
	}
	return it.writeNote(b)
}

// textOf is the segment's line; op is the item it closes, first whether it is op's first segment.
func (sg *stmtSeg) textOf(op *stmtItem, first bool) string {
	if sg.text == "" {
		switch sg.kind {
		case segClose:
			closer := "}"
			if op.textOf(); first && op.closerOf() != "" {
				closer = op.closerOf()
			}
			sg.text = tabs(sg.indent) + closer + "\n"
		case segElse:
			sg.text = tabs(sg.indent) + "} else {\n"
		case segElseIf:
			sg.text = tabs(sg.indent) + "} else " + goRenderStmt(sg.node) + "\n"
		}
	}
	return sg.text
}

// tabs is n tabs, from a shared string for the usual depths.
func tabs(n int) string {
	const t = "\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t"
	if n <= 0 {
		return ""
	}
	if n <= len(t) {
		return t[:n]
	}
	return strings.Repeat("\t", n)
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
	return string(s.root().render(nil))
}

// textIn is String rendered in scratch, which the caller reuses for the next body: one allocation, the string's.
func (s *stmtList) textIn(scratch *[]byte) string {
	b := s.root().render((*scratch)[:0])
	*scratch = b
	return string(b)
}

func (s *stmtList) root() *stmtList {
	for s.parent != nil {
		s = s.parent
	}
	return s
}

func (s *stmtList) render(b []byte) []byte {
	for i := range s.items {
		it := &s.items[i]
		b = it.writeTo(b)
		if it.body != nil {
			b = it.body.render(b)
		}
		for j := range it.segsOf() {
			sg := &it.ext.segs[j]
			b = append(b, sg.textOf(it, j == 0)...)
			if sg.body != nil {
				b = sg.body.render(b)
			}
		}
	}
	return b
}

// newlines is how many lines String writes, counted from the nodes without rendering them.
func (s *stmtList) newlines() int {
	n := 0
	for i := range s.items {
		it := &s.items[i]
		switch {
		case it.text != "":
			n += strings.Count(it.text, "\n")
		case it.node != nil:
			n += 1 + nlStmt(it.node) + strings.Count(it.noteOf(), "\n")
		}
		if it.body != nil {
			n += it.body.newlines()
		}
		for j := range it.segsOf() {
			sg := &it.ext.segs[j]
			switch {
			case sg.text != "":
				n += strings.Count(sg.text, "\n")
			case sg.kind == segClose && j == 0 && it.node != nil && it.text != "":
				n += 1 + strings.Count(it.closerOf(), "\n")
			case sg.kind == segElseIf:
				n += 1 + nlStmt(sg.node)
			default:
				n++
			}
			if sg.body != nil {
				n += sg.body.newlines()
			}
		}
	}
	return n
}

// nlStmt is the newlines in goRenderStmt(s), the whole line including a func-literal opener's closer.
func nlStmt(s ast.Stmt) int {
	switch s := s.(type) {
	case *ast.AssignStmt:
		return nlXs(s.Lhs) + nlXs(s.Rhs)
	case *ast.ReturnStmt:
		return nlXs(s.Results)
	case *ast.ExprStmt:
		return nlX(s.X)
	case *ast.IncDecStmt:
		return nlX(s.X)
	case *ast.DeferStmt:
		return nlX(s.Call)
	case *ast.GoStmt:
		return nlX(s.Call)
	case *ast.DeclStmt:
		spec := s.Decl.(*ast.GenDecl).Specs[0].(*ast.ValueSpec)
		return nlX(spec.Type) + nlXs(spec.Values)
	case *ast.IfStmt:
		return nlInit(s.Init) + nlX(s.Cond)
	case *ast.SwitchStmt:
		return nlInit(s.Init) + nlX(s.Tag)
	case *ast.TypeSwitchStmt:
		return nlStmt(s.Assign)
	case *ast.ForStmt:
		return nlInit(s.Init) + nlX(s.Cond) + nlInit(s.Post)
	case *ast.RangeStmt:
		return nlX(s.Key) + nlX(s.Value) + nlX(s.X)
	case *ast.CaseClause:
		return nlXs(s.List)
	case *commentStmt:
		return strings.Count(s.text, "\n")
	case *notedStmt:
		return nlStmt(s.Stmt) + strings.Count(s.note, "\n")
	case *leadStmt:
		n := len(s.lead) + nlStmt(s.Stmt)
		for _, l := range s.lead {
			n += strings.Count(l, "\n")
		}
		return n
	}
	return 0
}

func nlInit(s ast.Stmt) int {
	if s == nil {
		return 0
	}
	return nlStmt(s)
}

func nlXs(xs []ast.Expr) int {
	n := 0
	for _, x := range xs {
		n += nlX(x)
	}
	return n
}

// nlX is the newlines in goRender(x): text leaves and literals, and the bodies of func literals.
func nlX(x ast.Expr) int {
	switch x := x.(type) {
	case nil:
		return 0
	case *ast.Ident:
		return strings.Count(x.Name, "\n")
	case *ast.BasicLit:
		return strings.Count(x.Value, "\n")
	case *ast.CallExpr:
		return nlX(x.Fun) + nlXs(x.Args)
	case *ast.UnaryExpr:
		return nlX(x.X)
	case *ast.SelectorExpr:
		return nlX(x.X)
	case *ast.ParenExpr:
		return nlX(x.X)
	case *ast.StarExpr:
		return nlX(x.X)
	case *ast.TypeAssertExpr:
		return nlX(x.X) + nlX(x.Type)
	case *ast.IndexExpr:
		return nlX(x.X) + nlX(x.Index)
	case *ast.BinaryExpr:
		return nlX(x.X) + nlX(x.Y)
	case *ast.KeyValueExpr:
		return nlX(x.Key) + nlX(x.Value)
	case *ast.CompositeLit:
		return nlX(x.Type) + nlXs(x.Elts)
	case *ast.IndexListExpr:
		return nlX(x.X) + nlXs(x.Indices)
	case *ast.SliceExpr:
		return nlX(x.X) + nlX(x.Low) + nlX(x.High)
	case *ast.Ellipsis:
		return nlX(x.Elt)
	case *ast.ArrayType:
		return nlX(x.Len) + nlX(x.Elt)
	case *ast.MapType:
		return nlX(x.Key) + nlX(x.Value)
	case *ast.FuncType:
		return nlSig(x)
	case *ast.InterfaceType:
		n := 0
		for _, m := range x.Methods.List {
			n += nlSig(m.Type.(*ast.FuncType))
		}
		return n
	case *closureExpr:
		return x.newlines()
	case *ast.FuncLit:
		n := nlSig(x.Type)
		switch {
		case x.Body == nil || len(x.Body.List) == 0:
		case x.Body.Lbrace == builtBlock:
			n += nlLines(x.Body.List) + 1
		default:
			for _, s := range x.Body.List {
				n += nlNested(s)
			}
		}
		return n
	}
	return strings.Count(goRender(x), "\n")
}

func nlSig(ft *ast.FuncType) int {
	return nlFields(ft.Params) + nlFields(ft.Results)
}

func nlFields(fl *ast.FieldList) int {
	n := 0
	if fl != nil {
		for _, fd := range fl.List {
			n += nlX(fd.Type)
		}
	}
	return n
}

// nlNested is the newlines in goRenderNested(s).
func nlNested(s ast.Stmt) int {
	n := nlStmt(s)
	var list []ast.Stmt
	switch s := s.(type) {
	case *ast.IfStmt:
		list = s.Body.List
		if s.Else != nil {
			n += nlNested(s.Else)
		}
	case *ast.BlockStmt:
		list = s.List
	case *ast.SwitchStmt:
		list = s.Body.List
	case *ast.TypeSwitchStmt:
		list = s.Body.List
	case *ast.ForStmt:
		list = s.Body.List
	case *ast.RangeStmt:
		list = s.Body.List
	case *ast.CaseClause:
		list = s.Body
	case *ast.LabeledStmt:
		return n + nlNested(s.Stmt)
	}
	for _, st := range list {
		n += nlNested(st)
	}
	return n
}

// nlLines is the newlines in goRenderLines(list).
func nlLines(list []ast.Stmt) int {
	n := len(list)
	for _, s := range list {
		n += nlMulti(s)
	}
	return n
}

// nlMulti is the newlines in goRenderMulti(s).
func nlMulti(s ast.Stmt) int {
	n := nlStmt(s)
	switch s := s.(type) {
	case *ast.IfStmt:
		n += 1 + nlLines(s.Body.List)
		if s.Else != nil {
			n += nlMulti(s.Else)
		}
	case *ast.BlockStmt:
		n += 1 + nlLines(s.List)
	case *ast.SwitchStmt:
		n += 1 + nlLines(s.Body.List)
	case *ast.TypeSwitchStmt:
		n += 1 + nlLines(s.Body.List)
	case *ast.ForStmt:
		n += 1 + nlLines(s.Body.List)
	case *ast.RangeStmt:
		n += 1 + nlLines(s.Body.List)
	case *ast.CaseClause:
		n += nlLines(s.Body)
	case *ast.LabeledStmt:
		n += 1 + nlMulti(s.Stmt)
	}
	return n
}

// source is the closure's text, rendered the first time it is read.
func (x *closureExpr) source() string {
	if x.text == "" {
		x.text = strings.TrimSpace(x.body.String())
	}
	return x.text
}

// newlines is the closure's text's newlines: its statements' less the closer's.
func (x *closureExpr) newlines() int {
	if x.text != "" {
		return strings.Count(x.text, "\n")
	}
	return x.body.newlines() - 1
}

func (x *closureExpr) hasDirective() bool {
	if x.text != "" {
		return strings.Contains(x.text, "\n//line ")
	}
	return x.body.hasDirective(true)
}

// hasDirective reports whether String would hold a //line directive after a newline, read from the nodes; first: nothing is written before s.
func (s *stmtList) hasDirective(first bool) bool {
	for i := range s.items {
		it := &s.items[i]
		switch {
		case it.text != "":
			if strings.Contains(it.text, "\n//line ") || !first && strings.HasPrefix(it.text, "//line ") {
				return true
			}
		case it.node != nil:
			if dirStmt(it.node, false) {
				return true
			}
		}
		first = false
		if it.body != nil && it.body.hasDirective(false) {
			return true
		}
		for j := range it.segsOf() {
			sg := &it.ext.segs[j]
			if sg.kind == segElseIf && dirStmt(sg.node, false) || sg.body != nil && sg.body.hasDirective(false) {
				return true
			}
		}
	}
	return false
}

// dirStmt mirrors goRenderStmt for hasDirective; multi: the statement starts a line of a block literal.
func dirStmt(s ast.Stmt, multi bool) bool {
	switch s := s.(type) {
	case *commentStmt:
		return dirText(s.text, multi)
	case *notedStmt:
		return dirStmt(s.Stmt, multi) || dirText(s.note, false)
	case *leadStmt:
		for i, l := range s.lead {
			if dirText(l, multi || i > 0) {
				return true
			}
		}
		return dirStmt(s.Stmt, true)
	}
	found := false
	ast.Inspect(s, func(n ast.Node) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *ast.Ident:
			found = dirText(n.Name, false)
		case *ast.BasicLit:
			found = dirText(n.Value, false)
		case *closureExpr:
			found = n.hasDirective()
			return false
		case *ast.FuncLit:
			found = dirX(n.Type)
			if n.Body != nil && n.Body != openBody {
				for _, b := range n.Body.List {
					found = found || dirBlock(b, n.Body.Lbrace == builtBlock)
				}
			}
			return false
		case *ast.BlockStmt, *commentStmt, *notedStmt, *leadStmt: // a header's block, and what dirBlock reads
			return false
		}
		return true
	})
	return found
}

// dirBlock is dirStmt for a statement in a func literal's body, through the blocks the hand renderer writes out.
func dirBlock(s ast.Stmt, multi bool) bool {
	if dirStmt(s, multi) {
		return true
	}
	var list []ast.Stmt
	switch s := s.(type) {
	case *ast.IfStmt:
		list = s.Body.List
		if s.Else != nil && dirBlock(s.Else, false) {
			return true
		}
	case *ast.BlockStmt:
		list = s.List
	case *ast.SwitchStmt:
		list = s.Body.List
	case *ast.TypeSwitchStmt:
		list = s.Body.List
	case *ast.ForStmt:
		list = s.Body.List
	case *ast.RangeStmt:
		list = s.Body.List
	case *ast.CaseClause:
		list = s.Body
	case *ast.LabeledStmt:
		return dirBlock(s.Stmt, multi)
	}
	for _, b := range list {
		if dirBlock(b, multi) {
			return true
		}
	}
	return false
}

func dirX(x ast.Expr) bool {
	return x != nil && dirStmt(&ast.ExprStmt{X: x}, false)
}

// dirText: text holds a //line directive after a newline; atLine: a newline comes right before it.
func dirText(text string, atLine bool) bool {
	return strings.Contains(text, "\n//line ") || atLine && strings.HasPrefix(text, "//line ")
}

// mentions reports whether the identifier word is a whole word in String, read from the nodes' names, literals and comments.
func (s *stmtList) mentions(word string) bool {
	for i := range s.items {
		it := &s.items[i]
		if it.text != "" && it.node == nil && usesGoName(it.text, word) || it.node != nil && nodeMentions(it.node, word) || usesGoName(it.noteOf(), word) {
			return true
		}
		if it.body != nil && it.body.mentions(word) {
			return true
		}
		for j := range it.segsOf() {
			sg := &it.ext.segs[j]
			if sg.node != nil && nodeMentions(sg.node, word) || sg.body != nil && sg.body.mentions(word) {
				return true
			}
		}
	}
	return false
}

func nodeMentions(n ast.Node, word string) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *ast.Ident:
			found = usesGoName(n.Name, word)
		case *ast.BasicLit:
			found = usesGoName(n.Value, word)
		case *closureExpr:
			found = n.body.mentions(word)
			return false
		case *commentStmt:
			found = usesGoName(n.text, word)
			return false
		case *notedStmt:
			found = usesGoName(n.note, word) || nodeMentions(n.Stmt, word)
			return false
		case *leadStmt:
			found = usesGoName(strings.Join(n.lead, "\n"), word) || nodeMentions(n.Stmt, word)
			return false
		}
		return true
	})
	return found
}

func (s *stmtList) truncate(mark int) { s.items = s.items[:mark] }

func (s *stmtList) insert(mark int, o *stmtList) { s.items = slices.Insert(s.items, mark, o.items...) }

// emittedSince reports whether anything but //line directives was written after mark.
func (s *stmtList) emittedSince(mark int) bool {
	for i := range s.items[mark:] {
		it := &s.items[mark+i]
		if it.body != nil || it.text == "" && it.node != nil && !bareExpr(it.node) {
			return true
		}
		for l := range strings.SplitSeq(it.textOf(), "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//line ") {
				return true
			}
		}
	}
	return false
}

// hasSuffix reports whether the text written so far ends in suffix, reading back through the openers above.
func (s *stmtList) hasSuffix(suffix string) bool {
	if n := len(s.items); n > 0 {
		if it := &s.items[n-1]; it.text == "" && it.body == nil && !endsInLeaf(it.node, it.indent) {
			return false // its line ends with its statement's own syntax, which no suffix of a leaf's text reaches
		}
	}
	tail, from := "", s
	for l := s; l != nil && len(tail) < len(suffix); from, l = l, l.parent {
		for i := len(l.items) - 1; i >= 0 && len(tail) < len(suffix); i-- {
			tail = l.items[i].textUpTo(from) + tail
		}
	}
	return strings.HasSuffix(tail, suffix)
}

// textUpTo is the item's text through its bodies, stopping before open, the body writing is still in.
func (it *stmtItem) textUpTo(open *stmtList) string {
	b := []byte(it.textOf())
	if it.body == open {
		return it.text
	}
	if it.body != nil {
		b = it.body.render(b)
	}
	for j := range it.segsOf() {
		sg := &it.ext.segs[j]
		b = append(b, sg.textOf(it, j == 0)...)
		if sg.body == open {
			return string(b)
		}
		if sg.body != nil {
			b = sg.body.render(b)
		}
	}
	return string(b)
}

// bareExpr: s renders as a leaf's text alone, which may be blank or a //line directive.
func bareExpr(s ast.Stmt) bool {
	e, ok := s.(*ast.ExprStmt)
	if !ok {
		return false
	}
	switch e.X.(type) {
	case nil, *ast.Ident:
		return true
	}
	return false
}

// endsInLeaf: s's line may end in text a leaf holds (`a()\npanic(...)`), or is a call at column 1 whose callee is a leaf.
func endsInLeaf(s ast.Stmt, indent int) bool {
	var last ast.Expr
	switch s := s.(type) {
	case *ast.ExprStmt:
		last = s.X
	case *ast.AssignStmt:
		last = s.Rhs[len(s.Rhs)-1]
	case *ast.ReturnStmt:
		if len(s.Results) > 0 {
			last = s.Results[len(s.Results)-1]
		}
	case *ast.DeferStmt, *ast.GoStmt:
		return false
	default:
		return true
	}
	switch x := last.(type) {
	case *ast.Ident:
		return true
	case *ast.CallExpr:
		fun, ok := x.Fun.(*ast.Ident)
		return ok && (indent == 0 || strings.Contains(fun.Name, "\n"))
	}
	return false
}

// endsDirective: the last line String writes is a //line directive.
func (s *stmtList) endsDirective() bool {
	if len(s.items) == 0 {
		return false
	}
	it := &s.items[len(s.items)-1]
	if n := len(it.segsOf()); n > 0 {
		if b := it.ext.segs[n-1].body; b != nil && len(b.items) > 0 {
			return b.endsDirective()
		}
		return false
	}
	if it.body != nil && len(it.body.items) > 0 {
		return it.body.endsDirective()
	}
	if it.node != nil {
		return false
	}
	i := strings.LastIndexByte(strings.TrimSuffix(it.text, "\n"), '\n') + 1
	return strings.HasPrefix(it.text[i:], "//line ")
}

// splitDirective leaves a trailing //line directive as its own item so a label can go above it.
func (s *stmtList) splitDirective() bool {
	if len(s.items) == 0 || s.items[len(s.items)-1].body != nil || s.items[len(s.items)-1].node != nil {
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
		panic("rugaroo: codegen left a block open: " + f.buf.parent.items[len(f.buf.parent.items)-1].textOf())
	}
}
