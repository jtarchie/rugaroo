package compiler

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// unrollRequires rewrites each load-time loop that only requires files into those requires, when the list and the names
// are known from the source and the directory (decision 665):
//
//	%w[object class].each { |f| require_relative "core_ext/#{f}" }
//	Dir.glob("lexers/*.rb", base: __dir__).each { |f| require_relative f }
//	Dir[File.join(__dir__, "ext", "*.rb")].sort.each { |f| require f }
func (c *Compiler) unrollRequires(f *File, name string) {
	if f.Root == nil || f.Root.Statements == nil || !strings.Contains(string(f.Src), ".each") {
		return
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return
	}
	u := &unroller{c: c, file: abs}
	u.statements(f.Root.Statements)
}

type unroller struct {
	c    *Compiler
	file string // the source file's absolute path
	name string // the loop's variable and the value it has now
	val  string
}

// statements rewrites the loops among st, and in what runs with it as the file loads: an if's arms, a begin's body.
func (u *unroller) statements(st *parser.StatementsNode) {
	if st == nil {
		return
	}
	var out []parser.Node
	changed := false
	for _, s := range st.Body {
		if reqs, ok := u.loop(s); ok {
			out = append(out, reqs...)
			changed = true
			continue
		}
		out = append(out, s)
		switch s := s.(type) {
		case *parser.IfNode:
			u.statements(s.Statements)
			if els, ok := s.Subsequent.(*parser.ElseNode); ok {
				u.statements(els.Statements)
			}
		case *parser.UnlessNode:
			u.statements(s.Statements)
			if s.ElseClause != nil {
				u.statements(s.ElseClause.Statements)
			}
		case *parser.BeginNode:
			u.statements(s.Statements)
		}
	}
	if changed {
		st.Body = out
	}
}

// loop is the requires of `LIST.each { |f| require NAME }`.
func (u *unroller) loop(n parser.Node) ([]parser.Node, bool) {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "each" || call.Receiver == nil || call.Arguments != nil {
		return nil, false
	}
	blk, ok := call.Block.(*parser.BlockNode)
	if !ok {
		return nil, false
	}
	req, ok := soleStmt(blk.Body).(*parser.CallNode)
	if !ok || req.Receiver != nil || req.Name != "require" && req.Name != "require_relative" || len(callArgs(req)) != 1 || req.Block != nil {
		return nil, false
	}
	bp, ok := blk.Parameters.(*parser.BlockParametersNode)
	if !ok || bp.Parameters == nil || len(bp.Parameters.Requireds) != 1 || len(bp.Parameters.CompactChildNodes()) != 1 {
		return nil, false
	}
	p, ok := bp.Parameters.Requireds[0].(*parser.RequiredParameterNode)
	if !ok {
		return nil, false
	}
	list, ok := u.list(call.Receiver)
	if !ok {
		return nil, false
	}
	out := make([]parser.Node, 0, len(list))
	u.name = p.Name
	defer func() { u.name = "" }()
	for _, v := range list {
		u.val = v
		name, ok := u.str(callArgs(req)[0])
		if !ok {
			return nil, false
		}
		one := *req
		if filepath.IsAbs(name) { // the same file as require_relative names it
			rel, err := filepath.Rel(filepath.Dir(u.file), name)
			if err != nil {
				return nil, false
			}
			name, one.Name = filepath.ToSlash(rel), "require_relative"
		}
		str := &parser.StringNode{Location: callArgs(req)[0].GetLocation()}
		str.Unescaped.Value = name
		one.Arguments = &parser.ArgumentsNode{Location: req.Arguments.Location, Arguments: []parser.Node{str}}
		out = append(out, &one)
	}
	return out, true
}

// list is the strings a loop goes over: an Array of them, or the files of a directory.
func (u *unroller) list(n parser.Node) ([]string, bool) {
	switch n := n.(type) {
	case *parser.ArrayNode:
		out := make([]string, 0, len(n.Elements))
		for _, e := range n.Elements {
			s, ok := u.str(e)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	case *parser.CallNode:
		if n.Name == "sort" && n.Arguments == nil && n.Block == nil && n.Receiver != nil {
			if d, ok := n.Receiver.(*parser.CallNode); ok {
				return u.glob(d)
			}
			return nil, false
		}
		return u.glob(n)
	}
	return nil, false
}

// glob is `Dir.glob("dir/*.rb", base: d)`, `Dir["/dir/*.rb"]`: a pattern whose last part alone has a wildcard, in the
// sorted order Dir.glob gives.
func (u *unroller) glob(n *parser.CallNode) ([]string, bool) {
	args := callArgs(n)
	if constName(n.Receiver) != "Dir" && constName(n.Receiver) != "::Dir" || n.Name != "glob" && n.Name != "[]" || n.Block != nil || len(args) == 0 || len(args) > 2 {
		return nil, false
	}
	pattern, ok := u.str(args[0])
	if !ok {
		return nil, false
	}
	base := ""
	if len(args) == 2 {
		kw, isKw := args[1].(*parser.KeywordHashNode)
		if !isKw || len(kw.Elements) != 1 {
			return nil, false
		}
		as, isAssoc := kw.Elements[0].(*parser.AssocNode)
		if !isAssoc {
			return nil, false
		}
		if k, isSym := as.Key.(*parser.SymbolNode); !isSym || k.Unescaped.Value != "base" {
			return nil, false
		}
		if base, ok = u.str(as.Value); !ok {
			return nil, false
		}
	}
	dir, last := path.Split(pattern)
	at := dir
	if !path.IsAbs(dir) {
		at = path.Join(base, dir)
	}
	if !path.IsAbs(at) || strings.ContainsAny(dir, "*?[{\\") || strings.ContainsAny(last, "{\\") || strings.Contains(last, "**") {
		return nil, false // a relative pattern with no base: reads the directory the program runs in
	}
	ents, err := u.c.disk.readDir(at)
	if err != nil {
		return nil, false
	}
	var out []string
	for _, e := range ents {
		m, err := path.Match(last, e.Name())
		if err != nil {
			return nil, false
		}
		if m && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, dir+e.Name())
		}
	}
	return out, true
}

// str is a string the source alone decides: a literal, `__dir__`, `File.join`, `File.expand_path`, the loop's variable.
func (u *unroller) str(n parser.Node) (string, bool) {
	switch n := n.(type) {
	case *parser.StringNode:
		return n.Unescaped.Value, true
	case *parser.SourceFileNode:
		return u.file, true
	case *parser.LocalVariableReadNode:
		return u.val, u.name != "" && n.Name == u.name
	case *parser.InterpolatedStringNode:
		var b strings.Builder
		for _, p := range n.Parts {
			if es, ok := p.(*parser.EmbeddedStatementsNode); ok {
				p = soleStmt(es.Statements)
			}
			s, ok := u.str(p)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
		return b.String(), true
	case *parser.CallNode:
		return u.pathCall(n)
	}
	return "", false
}

func (u *unroller) pathCall(n *parser.CallNode) (string, bool) {
	if n.Block != nil {
		return "", false
	}
	var args []string
	for _, a := range callArgs(n) {
		s, ok := u.str(a)
		if !ok {
			return "", false
		}
		args = append(args, s)
	}
	recv := constName(n.Receiver)
	switch {
	case n.Receiver == nil && n.Name == "__dir__" && len(args) == 0:
		return filepath.Dir(u.file), true
	case recv != "File" && recv != "::File":
	case n.Name == "join" && len(args) > 0:
		return path.Join(args...), true
	case n.Name == "dirname" && len(args) == 1:
		return path.Dir(args[0]), true
	case n.Name == "basename" && len(args) == 1:
		return path.Base(args[0]), true
	case n.Name == "basename" && len(args) == 2:
		return strings.TrimSuffix(path.Base(args[0]), args[1]), args[1] != ".*"
	case n.Name == "expand_path" && len(args) == 1 && path.IsAbs(args[0]):
		return path.Clean(args[0]), true
	case n.Name == "expand_path" && len(args) == 2 && path.IsAbs(args[1]) && !strings.HasPrefix(args[0], "~"):
		if path.IsAbs(args[0]) {
			return path.Clean(args[0]), true
		}
		return path.Join(args[1], args[0]), true
	}
	return "", false
}
