package compiler

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
)

// stdImportAlias is the name a std package is imported under when its own name is taken (stdImports' key for it).
var stdImportAlias = map[string]string{"math/rand/v2": "mrand"}

// stdImports replaces goimports, which runs the go command; a package missing here fails `go build` with "undefined: name".
var stdImports = map[string]string{
	"big": "math/big", "bits": "math/bits", "binary": "encoding/binary", "bufio": "bufio", "bytes": "bytes", "cmp": "cmp", "context": "context",
	"errors": "errors", "exec": "os/exec", "fmt": "fmt", "fnv": "hash/fnv", "fs": "io/fs", "filepath": "path/filepath", "http": "net/http",
	"io": "io", "iter": "iter", "json": "encoding/json", "maphash": "hash/maphash", "maps": "maps", "math": "math", "mime": "mime", "tls": "crypto/tls",
	"net": "net", "netip": "net/netip", "os": "os", "rand": "crypto/rand", "mrand": "math/rand/v2", "regexp": "regexp",
	"runtime": "runtime", "signal": "os/signal", "syscall": "syscall", "slices": "slices", "sort": "sort", "strconv": "strconv",
	"strings": "strings", "sync": "sync", "atomic": "sync/atomic",
	"base64": "encoding/base64", "hex": "encoding/hex", "md5": "crypto/md5", "sha1": "crypto/sha1",
	"sha256": "crypto/sha256", "sha512": "crypto/sha512", "crc32": "hash/crc32", "syntax": "regexp/syntax",
	"gzip": "compress/gzip", "zlib": "compress/zlib",
	"time": "time", "unicode": "unicode", "unsafe": "unsafe", "weak": "weak", "url": "net/url", "user": "os/user",
	"utf16": "unicode/utf16", "utf8": "unicode/utf8", "regexp2": "github.com/dlclark/regexp2",
}

// keptCode is what the tables built from the kept program ask of it (decisions 431, 432).
type keptCode interface {
	keptFunc(shape string) bool // a *func value of this funcShape can exist
	keptString(s string) bool   // a string literal with this text is in kept code
}

// allKept answers for an unpruned program: everything is kept.
type allKept struct{}

func (allKept) keptFunc(string) bool   { return true }
func (allKept) keptString(string) bool { return true }

// errPruneIncomplete: a dispatcher became reachable after the tables went out (a type-switch case unlocked late); the caller recompiles emitting every one first.
var errPruneIncomplete = errors.New("pruning reached dispatchers emitted lazily")

// keepPCs sets rbKeepPCs to false when nothing the pruner kept calls
// rbBacktrace but rbPrintUncaught, whose full report RUGAROO_BACKTRACE turns
// on at run time (and with it the capture): a rescue then skips
// runtime.Callers (decision 343).
func keepPCs(f *ast.File) {
	read := false
	var konst *ast.ValueSpec
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Name.Name == "rbPrintUncaught" || d.Body == nil {
				continue
			}
			ast.Inspect(d.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "rbBacktrace" {
						read = true
					}
				}
				return !read
			})
		case *ast.GenDecl:
			for _, s := range d.Specs {
				if vs, ok := s.(*ast.ValueSpec); ok && d.Tok == token.CONST && len(vs.Names) == 1 && vs.Names[0].Name == "rbKeepPCs" {
					konst = vs
				}
			}
		}
	}
	if konst != nil && !read {
		konst.Values = []ast.Expr{ast.NewIdent("false")}
	}
}

// addFrameLabels emits rbFrameLabels, the Go function → Ruby label table
// Exception#backtrace reads (decision 106), when the pruned program kept
// its reader: one entry per kept function the compiler labelled.
func addFrameLabels(fset *token.FileSet, f *ast.File, labels map[string]string) error {
	kept := map[string]bool{}
	reader := false
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		name := fd.Name.Name
		if fd.Recv != nil && len(fd.Recv.List) > 0 {
			name = recvName(fd.Recv.List[0].Type) + "." + name
		}
		kept[name] = true
		if name == "rbBacktraceFrames" {
			reader = true
		}
	}
	if !reader {
		return nil
	}
	var b strings.Builder
	b.WriteString("package main\n\nvar rbFrameLabels = map[string]string{\n")
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if kept[k] {
			fmt.Fprintf(&b, "\t%q: %q,\n", k, labels[k])
		}
	}
	b.WriteString("}\n")
	t, err := parser.ParseFile(fset, "labels.go", b.String(), parser.ParseComments)
	if err != nil {
		return fmt.Errorf("gofmt: %w", err)
	}
	merge(f, t)
	return nil
}

// merge appends t's declarations and comments to f: both came from one FileSet, t after f, so positions stay in order for the printer.
func merge(f, t *ast.File) {
	f.Decls = append(f.Decls, t.Decls...)
	f.Comments = append(f.Comments, t.Comments...)
}

// formatGo prunes src to what main reaches (noPrune or RUGAROO_NO_PRUNE=1 keeps everything), adds the std imports it refers to, and gofmts it. src is the program without its forwarders, dispatchers and tables: next emits those in batches for what the pruned program so far reaches (most are never reached), until it returns nil.
func formatGo(units *goOut, lazy map[string]bool, next func(reached, selected func(string) bool, kept keptCode) ([]goUnit, error), labels map[string]string, noPrune bool, env envConfig, preamble string, roots []string, anyTested map[string]bool) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := units.file(fset)
	if err != nil {
		return nil, fmt.Errorf("gofmt: %w", err)
	}
	all := func(string) bool { return true }
	var p *pruner
	reached, selected := all, all
	var kept keptCode = allKept{}
	if !noPrune && !env.NoPrune {
		p = newPruner(lazy)
		for _, n := range roots { // what a library's callers may name: a func, a type or a method
			p.names[n], p.methodNames[n] = true, true
		}
		for cls := range anyTested {
			p.scope(cls, "_ToAny")
			p.scope(cls+"_Any", "_ToAny")
		}
		p.add(f.Decls)
		p.run()
		reached, selected, kept = p.reached, p.selected, p
	}
	for i := 0; ; i++ {
		more, err := next(reached, selected, kept)
		if err != nil {
			return nil, err
		}
		if more == nil {
			break
		}
		tail := &goOut{units: more, name: fmt.Sprintf("tail%d.go", i), delta: units.delta, parsed: units.parsed, offs: units.offs}
		t, err := tail.file(fset)
		if err != nil {
			return nil, fmt.Errorf("gofmt: %w", err)
		}
		merge(f, t)
		if p != nil {
			p.add(t.Decls)
			p.run()
		}
	}
	if p != nil {
		p.sweep(f)
		if env.PruneWhy {
			p.explain(f, os.Stderr)
		}
	}
	err = specializeSelf(fset, f, labels)
	if err != nil {
		return nil, err
	}
	inlineBlockLoops(f)
	inlineIdxSet(f)
	inlinePush(f)
	if p != nil {
		keepPCs(f)
	}
	err = addFrameLabels(fset, f, labels)
	if err != nil {
		return nil, err
	}
	used := usedStdImports([]ast.Node{f})
	buf, err := printChunks(fset, f, func(p token.Pos) int { return units.vline(fset, p) })
	if err != nil {
		return nil, fmt.Errorf("gofmt: %w", err)
	}
	out := tidyBraces(buf)
	if len(used) == 0 {
		return out, nil
	}
	// the printed file is gofmt's: `package x`, a blank line, the decls; the import block goes between
	var imp strings.Builder
	if used["C"] {
		imp.WriteString("\n" + cgoImport(f, preamble))
		delete(used, "C")
	}
	imp.WriteString("\nimport (\n")
	if !used["unsafe"] && hasLinkname(f) {
		imp.WriteString("\t_ \"unsafe\"\n")
	}
	for _, p := range slices.Sorted(maps.Keys(used)) {
		if alias := stdImportAlias[p]; alias != "" { // a package whose name clashes with another's (math/rand/v2 beside crypto/rand)
			imp.WriteString("\t" + alias + " " + strconv.Quote(p) + "\n")
			continue
		}
		imp.WriteString("\t" + strconv.Quote(p) + "\n")
	}
	imp.WriteString(")\n")
	pkg := bytes.Index(out, []byte("package "+f.Name.Name+"\n"))
	at := pkg + len("package "+f.Name.Name+"\n")
	return slices.Concat(out[:at], []byte(imp.String()), out[at:]), nil
}

// gofmtNumbers is gofmt's printer configuration with format.Node's normalization of number literals (the printer's unexported 1<<30 mode bit).
var gofmtNumbers = printer.Config{Mode: printer.UseSpaces | printer.TabIndent | printer.Mode(1<<30), Tabwidth: 8}

// chunkEnd is the first or last thing a chunk prints: a declaration or a comment group.
type chunkEnd struct {
	pos  token.Pos // a comment's last line's start, or a declaration's end
	decl ast.Decl
}

// chunk is a run of declarations and comments in one token.File.
type chunk struct {
	file        *token.File
	decls       []ast.Decl
	comments    []*ast.CommentGroup
	first, last chunkEnd
}

// chunksOf splits f into its token.Files' runs, in order.
func chunksOf(fset *token.FileSet, f *ast.File) []*chunk {
	var out []*chunk
	at := func(pos token.Pos, e chunkEnd) *chunk {
		tf := fset.File(pos)
		if len(out) == 0 || out[len(out)-1].file != tf {
			out = append(out, &chunk{file: tf, first: e})
		}
		c := out[len(out)-1]
		if e.pos > c.last.pos {
			c.last = e
		}
		return c
	}
	comment := func(cg *ast.CommentGroup) {
		c := at(cg.Pos(), chunkEnd{pos: cg.List[len(cg.List)-1].Pos()})
		c.comments = append(c.comments, cg)
	}
	ci := 0
	for _, d := range f.Decls {
		for ; ci < len(f.Comments) && f.Comments[ci].Pos() < d.Pos(); ci++ {
			comment(f.Comments[ci])
		}
		c := at(d.Pos(), chunkEnd{pos: d.End(), decl: d})
		c.decls = append(c.decls, d)
	}
	for _, cg := range f.Comments[ci:] {
		comment(cg)
	}
	return out
}

// printChunks prints f as format.Node would, a token.File's run at a time: go/printer compares comment offsets only within one file (decision 587).
func printChunks(fset *token.FileSet, f *ast.File, vline func(token.Pos) int) ([]byte, error) {
	var out, tmp bytes.Buffer
	var prev chunkEnd
	prevTok := token.ILLEGAL // the last declaration printed's, as go/printer's declList compares them
	for _, c := range chunksOf(fset, f) {
		sub := &ast.File{Package: c.file.Pos(0), Name: &ast.Ident{NamePos: c.file.Pos(0), Name: f.Name.Name}, Decls: c.decls, Comments: c.comments}
		head := c.file == fset.File(f.Package)
		if head {
			sub.Package, sub.Name = f.Package, f.Name
		}
		tmp.Reset()
		err := gofmtNumbers.Fprint(&tmp, fset, sub)
		if err != nil {
			return nil, fmt.Errorf("printing: %w", err)
		}
		b := tmp.Bytes()
		if !head {
			b = bytes.TrimLeft(bytes.TrimPrefix(b, []byte("package "+f.Name.Name)), "\n")
		}
		switch {
		case head || out.Len() == 0:
		case chunkBlank(fset, prev, c.first, prevTok, vline):
			out.WriteByte('\n')
		default:
			b, err = alignSeam(&out, b)
			if err != nil {
				return nil, err
			}
		}
		out.Write(b)
		prev = c.last
		if len(c.decls) > 0 {
			prevTok = declTok(c.decls[len(c.decls)-1])
		}
	}
	return out.Bytes(), nil
}

// chunkBlank: go/printer puts a blank line between x and y, printed in one call (printer.go's linebreak, writeCommentPrefix, writeCommentSuffix and print).
func chunkBlank(fset *token.FileSet, x, y chunkEnd, prevTok token.Token, vline func(token.Pos) int) bool {
	switch {
	case x.decl != nil && y.decl != nil:
		return vline(y.decl.Pos())-vline(x.pos) >= 2 || declTok(y.decl) != prevTok
	case x.decl != nil: // the first comment of a group after a declaration: the line break it drops counts again
		return true
	case y.decl != nil: // one line break after the comment, and one more for a blank line in the layout
		return vline(y.decl.Pos())-vline(x.pos) >= 2
	case fset.File(x.pos).Name() != fset.File(y.pos).Name():
		return true
	}
	return vline(y.pos)-vline(x.pos) >= 2
}

// alignSeam gofmts again the one-line declarations meeting at a seam with no blank line: go/printer aligns their bodies and comments as one block.
func alignSeam(out *bytes.Buffer, b []byte) ([]byte, error) {
	o := out.Bytes()
	up := len(o)
	for up > 0 {
		i := bytes.LastIndexByte(o[:up-1], '\n') + 1
		if !oneLineDecl(o[i:up]) {
			break
		}
		up = i
	}
	down := 0
	for down < len(b) {
		j := bytes.IndexByte(b[down:], '\n') + down + 1
		if j == down || !oneLineDecl(b[down:j]) || j < len(b) && strings.IndexByte("\t })", b[j]) >= 0 {
			break
		}
		down = j
	}
	if up == len(o) || down == 0 {
		return b, nil
	}
	block := slices.Concat([]byte("package p\n\n"), o[up:], b[:down])
	got, err := format.Source(block)
	if err != nil {
		return nil, fmt.Errorf("aligning a seam: %w", err)
	}
	out.Truncate(up)
	return slices.Concat(bytes.TrimPrefix(got, []byte("package p\n\n")), b[down:]), nil
}

func oneLineDecl(line []byte) bool {
	return bytes.HasPrefix(line, []byte("func ")) || bytes.HasPrefix(line, []byte("type ")) || bytes.HasPrefix(line, []byte("var ")) || bytes.HasPrefix(line, []byte("const "))
}

func declTok(d ast.Decl) token.Token {
	switch d := d.(type) {
	case *ast.GenDecl:
		return d.Tok
	case *ast.FuncDecl:
		return token.FUNC
	}
	return token.ILLEGAL
}

// cgoImport is `import "C"` under its preamble as line comments; a `// rugaroo:if Name` ... `// rugaroo:end` section
// is kept only when the pruned file still declares Name (the callback trampolines, decision 426).
func cgoImport(f *ast.File, preamble string) string {
	kept := map[string]bool{}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil {
			kept[fd.Name.Name] = true
		}
	}
	var b strings.Builder
	skip := false
	for line := range strings.Lines(preamble) {
		t := strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(t, "// rugaroo:if "); ok {
			skip = !kept[name]
			continue
		}
		if t == "// rugaroo:end" {
			skip = false
			continue
		}
		if skip {
			continue
		}
		if t == "" {
			b.WriteString("//\n")
			continue
		}
		b.WriteString("// " + strings.TrimRight(line, "\n") + "\n")
	}
	return b.String() + "import \"C\"\n"
}

// hasLinkname reports a go:linkname directive in f, which Go allows only in a file that imports unsafe.
func hasLinkname(f *ast.File) bool {
	return slices.ContainsFunc(f.Comments, func(cg *ast.CommentGroup) bool {
		return slices.ContainsFunc(cg.List, func(c *ast.Comment) bool { return strings.HasPrefix(c.Text, "//go:linkname ") })
	})
}

// usedStdImports is the import path of every std package a selector in nodes names (`strings.Join`: an Ident with no
// local Obj that stdImports knows).
func usedStdImports[N ast.Node](nodes []N) map[string]bool {
	used := map[string]bool{}
	for _, d := range nodes {
		ast.Inspect(d, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Obj == nil && stdImports[id.Name] != "" {
					used[stdImports[id.Name]] = true
				} else if ok && id.Obj == nil && id.Name == "C" { // cgo, under --cgo only (decision 426)
					used["C"] = true
				}
			}
			return true
		})
	}
	return used
}

// tidyBraces drops the blank line pruning leaves after `{` (a dropped first type-switch case) or before `}` (a switch shortened inside its block); the scanner keeps braces inside literals out of it.
func tidyBraces(src []byte) []byte {
	var sc scanner.Scanner
	file := token.NewFileSet().AddFile("", -1, len(src))
	sc.Init(file, src, nil, 0)
	var cuts []int
	for {
		pos, tok, _ := sc.Scan()
		if tok == token.EOF {
			break
		}
		o := file.Offset(pos)
		switch {
		case tok == token.LBRACE && o+2 < len(src) && src[o+1] == '\n' && src[o+2] == '\n':
			cuts = append(cuts, o+1)
		case tok == token.RBRACE:
			i := o - 1
			for i >= 0 && (src[i] == '\t' || src[i] == ' ') {
				i--
			}
			if i >= 1 && src[i] == '\n' && src[i-1] == '\n' {
				cuts = append(cuts, i)
			}
		}
	}
	if len(cuts) == 0 {
		return src
	}
	out := make([]byte, 0, len(src))
	prev := 0
	for _, c := range cuts {
		out = append(out, src[prev:c]...)
		prev = c + 1
	}
	return append(out, src[prev:]...)
}
