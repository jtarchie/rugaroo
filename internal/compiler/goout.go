package compiler

import (
	"bytes"
	"errors"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"slices"
	"strings"
)

// goOut places parsed units in one position space so that text and, later, built nodes print and prune as one file (decision 587).
type goOut struct {
	units    []goUnit // emitted, parsed or placed by file(): an emitProgram that redo discards costs neither
	line     int      // lines of the whole text so far
	delta    map[*token.File]int
	head     *ast.File
	decls    []ast.Decl
	comments []*ast.CommentGroup
	scope    *ast.Scope     //nolint:staticcheck // the parser's resolution, which the pruner and the import scan read through Ident.Obj
	unres    [][]*ast.Ident // each batch's: one growing list cost its size again in copies
	pending  string         // comments after a unit's last decl: one parse groups them with the next unit's doc comment
	err      error
	bad      string // the unit that did not parse, as parsed
	parsed   map[string]ast.Expr
	name     string // an emitNext tail's file name; chunkBlank tells files apart by it
	offs     []int  // the placer's line table scratch
}

// goUnit is text or a declaration built as nodes, which file() places instead of printing and parsing it again.
type goUnit struct {
	text string
	node *nodeUnit
}

// nodeUnit is what decl, declTight or funcDecl were given: a declaration, or a function head with its body.
type nodeUnit struct {
	decl           ast.Decl
	oneLine, tight bool
	note           string
	head           *ast.FuncDecl
	list           []ast.Stmt
	lines          int
}

// text is the unit as the text path writes it, ending in a newline.
func (n *nodeUnit) text() string {
	switch {
	case n.head != nil:
		return funcText(n.head, methodBody{list: n.list, lines: n.lines})
	case n.tight:
		return tightText(n.decl, n.oneLine)
	}
	return printDeclNode(n.decl, n.oneLine, n.note)
}

func (n *nodeUnit) budget() int {
	if n.head != nil {
		return n.lines
	}
	return 16 + 4*declSize(n.decl)
}

func (o *goOut) fileName() string {
	if o.name == "" {
		return "main.go"
	}
	return o.name
}

// unitPrefix gives a unit after the first its package clause; it is parsed over the end of the text before it.
const unitPrefix = "package main\n"

var goOutBatch = 256 << 10 // a var so the test can parse each unit alone

// Units must start at a line boundary because their line tables are joined end to end.
func (o *goOut) add(src string) {
	if src != "" {
		o.units = append(o.units, goUnit{text: src})
	}
}

// text carries its package clause in place (pre bytes) because ParseFile copies a string source but not a []byte one.
func (o *goOut) parse(fset *token.FileSet, text []byte, pre int, holdTail bool) {
	if len(text) == pre || o.err != nil {
		return
	}
	f, err := goparser.ParseFile(fset, o.fileName(), text, goparser.ParseComments|goparser.SkipObjectResolution)
	if err != nil {
		o.err, o.bad = err, string(text)
		return
	}
	resolveFile(f) // the parser's own pass binds the same (TestResolve) with a scope map per block
	src, comments := text[pre:], f.Comments
	if holdTail {
		last := f.Name.End()
		if len(f.Decls) > 0 {
			last = f.Decls[len(f.Decls)-1].End()
		}
		if i := slices.IndexFunc(comments, func(c *ast.CommentGroup) bool { return c.Pos() > last }); i >= 0 {
			cut := bytes.LastIndexByte(src[:fset.Position(comments[i].Pos()).Offset-pre], '\n') + 1
			src, o.pending, comments = src[:cut], string(src[cut:]), comments[:i]
		}
	}
	tf := fset.File(f.Package)
	if o.delta == nil {
		o.delta = map[*token.File]int{}
	}
	o.delta[tf] = o.line + 1 - tf.PositionFor(tf.Pos(pre), false).Line
	for _, l := range tf.Lines() { // the scanner's table, not a second pass over the text
		if l >= pre && l < pre+len(src) {
			o.line++
		}
	}
	if o.head == nil {
		o.head, o.scope = f, ast.NewScope(nil)
	}
	o.decls = append(o.decls, f.Decls...)
	o.comments = append(o.comments, comments...)
	for name, obj := range f.Scope.Objects { // the parser keeps a redeclaration's first object
		if o.scope.Objects[name] == nil {
			o.scope.Objects[name] = obj
		}
	}
	o.unres = append(o.unres, f.Unresolved)
}

// file is the whole program as one parse would give it, each batch its own token.File in fset.
func (o *goOut) file(fset *token.FileSet) (*ast.File, error) {
	var buf []byte // one parse per batch, reused: a parse per method cost +10% of a small program's format phase
	start := func() int {
		buf = buf[:0]
		if o.head != nil {
			buf = append(buf, unitPrefix...)
		}
		pre := len(buf)
		buf, o.pending = append(buf, o.pending...), ""
		return pre
	}
	pre := start()
	for i := 0; i < len(o.units); {
		u := o.units[i]
		if u.node == nil {
			buf = append(buf, u.text...)
			if len(buf)-pre >= goOutBatch {
				o.parse(fset, buf, pre, true)
				pre = start()
			}
			i++
			continue
		}
		lead := ""
		if len(buf) > pre {
			if trivia(buf[pre:]) {
				lead = string(buf[pre:])
			} else {
				o.parse(fset, buf, pre, true)
				lead = o.pending
			}
		}
		o.pending = ""
		next, text := o.run(fset, i, lead)
		pre = start()
		buf = append(buf, text...)
		i = next
	}
	o.parse(fset, buf, pre, false)
	o.units, o.pending = nil, ""
	if o.err != nil {
		return nil, o.err
	}
	if o.head == nil {
		return nil, errors.New("no package clause emitted")
	}
	for _, ids := range o.unres { // what one parse resolves at the end of the file: a name another unit declares
		for _, id := range ids {
			if obj := o.scope.Objects[id.Name]; obj != nil {
				id.Obj = obj
			}
		}
	}
	o.unres = nil
	h := o.head
	return &ast.File{Doc: h.Doc, Package: h.Package, Name: h.Name, Decls: o.decls, FileStart: h.FileStart, FileEnd: token.Pos(fset.Base() - 1),
		Scope: o.scope, Comments: o.comments}, nil // Unresolved left nil: nothing reads it
}

// runLines caps a run's synthetic lines so each stays wider than any printed line.
const runLines = 4096

// run places units from i in one token.File; a unit with a text leaf goes back to the parser, which the resolver would see as one name.
func (o *goOut) run(fset *token.FileSet, i int, lead string) (int, string) {
	if !trivia([]byte(lead)) {
		return i + 1, lead + o.units[i].node.text()
	}
	end, lines := i, 2+strings.Count(lead, "\n")
	for k := i; k < len(o.units); k++ {
		u := o.units[k]
		if u.node == nil {
			if !trivia([]byte(u.text)) {
				break
			}
			lines += strings.Count(u.text, "\n")
			continue
		}
		b := u.node.budget()
		if lines+b > runLines && end > i {
			break
		}
		lines += b
		end = k + 1
	}
	if o.parsed == nil {
		o.parsed = map[string]ast.Expr{}
	}
	p := placeIn(fset, o.fileName(), lines, o.offs)
	p.next() // the package clause printChunks writes and drops
	delta := o.line + 1 - (p.line + 1)
	first := len(o.decls)
	pending := lead
	cp := &cloner{} // a copy the placer and cloner then edit in place: placing a shared tree copied it twice
	cl := &cloner{parsed: o.parsed, own: true}
	p.own = true
	k := i
	for ; k < end; k++ {
		u := o.units[k]
		o.units[k] = goUnit{}
		if u.node == nil {
			pending += u.text
			continue
		}
		line, nc := p.line, len(p.comments)
		doc := p.trivia(pending)
		var placed ast.Decl
		if n := u.node; n.head != nil {
			placed = p.funcDecl(cp.decl(n.head).(*ast.FuncDecl), cp.stmts(n.list))
		} else {
			placed = p.decl(cp.decl(n.decl), n.oneLine, n.note)
		}
		cl.cur, cl.leaf = token.NoPos, false
		d := cl.decl(placed)
		if cl.leaf {
			p.line, p.comments = line, p.comments[:nc]
			pending += u.node.text()
			k++
			break
		}
		switch d := d.(type) {
		case *ast.FuncDecl:
			d.Doc = doc
		case *ast.GenDecl:
			d.Doc = doc
		}
		o.decls = append(o.decls, d)
		pending = ""
	}
	sub := &ast.File{Decls: o.decls[first:]}
	resolveFile(sub)
	for name, obj := range sub.Scope.Objects {
		if o.scope.Objects[name] == nil {
			o.scope.Objects[name] = obj
		}
	}
	o.unres = append(o.unres, sub.Unresolved)
	o.comments = append(o.comments, p.comments...)
	o.delta[p.file] = delta
	o.line = p.line + delta
	p.trimLines()
	o.offs = p.offs
	return k, pending
}

// trivia reports text that is only blank lines and // comments starting their line.
func trivia(text []byte) bool {
	for len(text) > 0 {
		line := text
		if i := bytes.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else {
			text = nil
		}
		if len(bytes.TrimSpace(line)) > 0 && !bytes.HasPrefix(line, []byte("//")) {
			return false
		}
	}
	return true
}

// trivia returns the last comment group when it ends on the line before the next: the parser's doc comment, which pruning drops with its declaration.
func (p *placer) trivia(text string) *ast.CommentGroup {
	var g *ast.CommentGroup
	for line := range strings.Lines(text) {
		t := strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(t) == "" {
			p.line++
			g = nil
			continue
		}
		if g == nil {
			g = &ast.CommentGroup{}
			p.comments = append(p.comments, g)
		}
		g.List = append(g.List, &ast.Comment{Slash: p.next(), Text: t})
	}
	return g
}

// vline is pos's line in the text one parse of every batch would read: the line go/printer's layout of the whole file saw.
func (o *goOut) vline(fset *token.FileSet, pos token.Pos) int {
	tf := fset.File(pos)
	return tf.PositionFor(pos, false).Line + o.delta[tf]
}
