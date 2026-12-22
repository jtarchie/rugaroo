package compiler

import (
	"bytes"
	"errors"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"slices"
)

// goOut places parsed units in one position space so that text and, later, built nodes print and prune as one file (decision 587).
type goOut struct {
	units    []string // emitted, parsed by file(): an emitProgram that redo discards costs no parse
	line     int      // lines of the whole text so far
	delta    map[*token.File]int
	head     *ast.File
	decls    []ast.Decl
	comments []*ast.CommentGroup
	scope    *ast.Scope //nolint:staticcheck // the parser's resolution, which the pruner and the import scan read through Ident.Obj
	unres    []*ast.Ident
	pending  string // comments after a unit's last decl: one parse groups them with the next unit's doc comment
	err      error
	bad      string // the unit that did not parse, as parsed
}

// unitPrefix gives a unit after the first its package clause; it is parsed over the end of the text before it.
const unitPrefix = "package main\n"

var goOutBatch = 256 << 10 // a var so the test can parse each unit alone

// Units must start at a line boundary because their line tables are joined end to end.
func (o *goOut) add(src string) {
	if src != "" {
		o.units = append(o.units, src)
	}
}

// text carries its package clause in place (pre bytes) because ParseFile copies a string source but not a []byte one.
func (o *goOut) parse(fset *token.FileSet, text []byte, pre int, holdTail bool) {
	if len(text) == pre || o.err != nil {
		return
	}
	f, err := goparser.ParseFile(fset, "main.go", text, goparser.ParseComments)
	if err != nil {
		o.err, o.bad = err, string(text)
		return
	}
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
	o.unres = append(o.unres, f.Unresolved...)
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
	for _, u := range o.units {
		buf = append(buf, u...)
		if len(buf)-pre >= goOutBatch {
			o.parse(fset, buf, pre, true)
			pre = start()
		}
	}
	o.parse(fset, buf, pre, false)
	o.units, o.pending = nil, ""
	if o.err != nil {
		return nil, o.err
	}
	if o.head == nil {
		return nil, errors.New("no package clause emitted")
	}
	var unres []*ast.Ident
	for _, id := range o.unres { // what one parse resolves at the end of the file: a name another unit declares
		if obj := o.scope.Objects[id.Name]; obj != nil {
			id.Obj = obj
			continue
		}
		unres = append(unres, id)
	}
	h := o.head
	return &ast.File{Doc: h.Doc, Package: h.Package, Name: h.Name, Decls: o.decls, FileStart: h.FileStart, FileEnd: token.Pos(fset.Base() - 1),
		Scope: o.scope, Unresolved: unres, Comments: o.comments}, nil
}

// vline is pos's line in the text one parse of every batch would read: the line go/printer's layout of the whole file saw.
func (o *goOut) vline(fset *token.FileSet, pos token.Pos) int {
	tf := fset.File(pos)
	return tf.PositionFor(pos, false).Line + o.delta[tf]
}
