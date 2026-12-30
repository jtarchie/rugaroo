package layout

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// The public API the compiler lists in a trailing comment (compiler.API).
type api struct {
	Classes []apiClass  `json:"classes"`
	Defs    []apiMethod `json:"defs"`
	Consts  []apiName   `json:"consts"`
}

type apiName struct {
	Ruby string `json:"ruby"`
	Go   string `json:"go"`
}

type apiClass struct {
	apiName
	Super   string      `json:"super"`
	Module  bool        `json:"module"`
	Value   bool        `json:"value"`
	New     *apiMethod  `json:"new"`
	Methods []apiMethod `json:"methods"`
}

type apiMethod struct {
	apiName
	Direct bool   `json:"direct"`
	Static bool   `json:"static"`
	Attr   bool   `json:"attr"`
	Iter   bool   `json:"iter"`
	Skip   string `json:"skip"`
	doc    string // its Ruby name in full, when it is not c#name
	meta   string // its receiver's type
	recv   string // a static method's receiver: the class object, as the wrapper names it
}

const apiMark = "\n// rugaroo:api "

func readAPI(src []byte) (*api, error) {
	i := bytes.LastIndex(src, []byte(apiMark))
	if i < 0 {
		return nil, errors.New("layout: the program was not compiled as a library")
	}
	a := &api{}
	err := json.Unmarshal(src[i+len(apiMark):], a)
	if err != nil {
		return nil, fmt.Errorf("layout: %w", err)
	}
	return a, nil
}

// libraryBody makes main's body what a require of the library runs: its constants and top-level code, with none of a
// program's start and end (signals, the exit status).
func (s *splitter) libraryBody(d *decl, text string) string {
	i := strings.Index(text, "func main()")
	head, rest := text[:i], text[i+len("func main()"):]
	for _, st := range d.node.(*ast.FuncDecl).Body.List[:3] { // rbTrapSignals, defer rbFlush, defer rbTopRecover (emitMain)
		var b strings.Builder
		b.WriteString(s.text(s.off(st.Pos()), s.off(st.End()), d, d.unit, map[string]bool{}))
		rest = strings.Replace(rest, b.String(), "", 1)
	}
	return head + "func init()" + rest
}

// apiNames are the package-level names wrappers use: the API's own, its classes' interfaces and objects, and every type a
// wrapped signature may hold.
func (s *splitter) apiNames() map[string]bool {
	out := map[string]bool{}
	for _, n := range s.pkg.Scope().Names() {
		if strings.HasPrefix(n, "rbLib") || n == "rbOpt" {
			out[n] = true
		}
	}
	for _, c := range s.api.Classes {
		out[c.Go], out[c.Go+"I"], out[c.Go+"_class"] = true, true, true
		if c.New != nil {
			out[c.New.Go] = true
		}
		for _, m := range c.Methods {
			out[m.Go] = true
		}
	}
	for _, m := range s.api.Defs {
		out[m.Go] = true
	}
	for _, c := range s.api.Consts {
		out[c.Go] = true
	}
	return out
}

// facade writes the packages a library's callers import: each class, method and constant of the API over plain Go types.
type facade struct {
	s      *splitter
	api    *api
	class  map[string]*apiClass // by Go name
	parent map[string]bool      // classes something inherits from
	files  map[string]*outFile
	taken  map[string]bool // unit, type and name of what is written
}

func (s *splitter) facade(files map[string]*outFile) {
	f := &facade{s: s, api: s.api, class: map[string]*apiClass{}, parent: map[string]bool{}, files: files, taken: map[string]bool{}}
	for i := range s.api.Classes {
		c := &s.api.Classes[i]
		f.class[c.Go] = c
		f.parent[c.Super] = true
	}
	for i := range s.api.Classes {
		f.writeClass(&s.api.Classes[i])
	}
	for _, m := range s.api.Defs {
		f.writeFunc(mainUnit, goName(m.Ruby), m, nil)
	}
	for _, c := range s.api.Consts {
		f.writeConst(c)
	}
}

// file is the public package for what lives in unit: the module's root for the top level, a directory per namespace.
func (f *facade) file(unit string) *outFile {
	name := path.Base(f.s.module)
	dir := ""
	if unit != mainUnit {
		name = f.s.idents[unit]
		dir = name + "/"
	}
	p := dir + ident(name) + ".go"
	if f.files[p] == nil {
		o := &outFile{imports: map[string]bool{}, pkg: ident(name)}
		f.files[p] = o
		boot := f.s.module + "/" + strings.TrimSuffix(f.s.dir(mainUnit), "/")
		if unit != mainUnit { // the library's constants and class tables are set by the program package's init
			o.imports["_ "+strconv.Quote(boot)] = true
		}
		fmt.Fprintf(&o.body, "\n// Error is a Ruby exception that left the library: errors.As finds it.\ntype Error = %s\n", f.rt("rbLibError", o))
	}
	return f.files[p]
}

func (f *facade) rt(name string, o *outFile) string {
	return f.s.qualified(f.s.pkg.Scope().Lookup(name), "", o.imports)
}

func (f *facade) obj(name string) types.Object { return f.s.pkg.Scope().Lookup(name) }

func (f *facade) unit(class string) string {
	if d := f.s.of[f.obj(class)]; d != nil {
		return d.unit
	}
	return f.s.unitOf(class) // a module: it has no type of its own
}

// public is a class's name in its package: Invoice for Billing::Invoice in billing.
func (f *facade) public(c *apiClass) string {
	segs := strings.Split(c.Ruby, "::")
	if len(segs) > 1 && f.unit(c.Go) != mainUnit && ident(segs[0]) == ident(f.unit(c.Go)) {
		segs = segs[1:]
	}
	return strings.Join(segs, "")
}

func (f *facade) publicIn(c *apiClass, unit string, o *outFile) string {
	u := f.unit(c.Go)
	if u == unit {
		return f.public(c)
	}
	dir := ""
	if u != mainUnit {
		dir = "/" + f.s.idents[u]
	}
	name := "pub" + ident(path.Base(f.s.module+dir)) // the generated package under internal/ has the plain name
	o.imports[name+" "+strconv.Quote(f.s.module+dir)] = true
	return name + "." + f.public(c)
}

// implType is the type a wrapper holds: the class's interface when a subclass may stand in for it.
func (f *facade) implType(c *apiClass, o *outFile) string {
	if t := f.obj(c.Go + "I"); t != nil && f.parent[c.Go] {
		return f.s.qualified(t, "", o.imports)
	}
	return "*" + f.s.qualified(f.obj(c.Go), "", o.imports)
}

func (f *facade) writeClass(c *apiClass) {
	unit := f.unit(c.Go)
	if t := f.obj(c.Go); c.Module || t == nil || f.s.of[t] == nil || !isStructType(t) {
		if !c.Module || !slices.ContainsFunc(c.Methods, func(m apiMethod) bool { return m.Static }) {
			return
		}
	}
	o := f.file(unit)
	b := &o.body
	name := f.public(c)
	if !c.Module {
		impl := f.implType(c, o)
		if sup := f.class[c.Super]; sup != nil {
			fmt.Fprintf(b, "\n// %s is %s, a %s.\ntype %s struct {\n\t%s\n\truby %s\n}\n", name, c.Ruby, sup.Ruby, name, f.publicIn(sup, unit, o), impl)
			fmt.Fprintf(b, "\n// %sFromRuby wraps the Ruby object; nil stays nil. Generated code uses it.\nfunc %sFromRuby(ruby %s) *%s {\n\tif ruby == nil {\n\t\treturn nil\n\t}\n\treturn &%s{%s: *%s(ruby), ruby: ruby}\n}\n", name, name, impl, name, name, f.public(sup), f.publicIn(sup, unit, o)+"FromRuby")
		} else {
			fmt.Fprintf(b, "\n// %s is %s.\ntype %s struct{ ruby %s }\n", name, c.Ruby, name, impl)
			fmt.Fprintf(b, "\n// %sFromRuby wraps the Ruby object; nil stays nil. Generated code uses it.\nfunc %sFromRuby(ruby %s) *%s {\n\tif ruby == nil {\n\t\treturn nil\n\t}\n\treturn &%s{ruby: ruby}\n}\n", name, name, impl, name, name)
		}
		fmt.Fprintf(b, "\n// Ruby is the object itself. Generated code uses it.\nfunc (x *%s) Ruby() %s {\n\tif x == nil {\n\t\treturn nil\n\t}\n\treturn x.ruby\n}\n", name, impl)
		if c.New != nil {
			m := *c.New
			m.doc = c.Ruby + ".new"
			f.writeFunc(unit, "New"+name, m, nil)
		}
	}
	for _, m := range c.Methods {
		n := goName(m.Ruby)
		if m.Static {
			if !c.Module { // Point.origin is PointOrigin
				n = name + n
			}
			m.doc = c.Ruby + "." + m.Ruby
			m.recv, m.meta = f.classObject(c, o), c.Go+"_Meta"
			f.writeFunc(unit, n, m, nil)
			continue
		}
		f.writeFunc(unit, n, m, c)
	}
}

func isStructType(o types.Object) bool {
	_, ok := o.Type().Underlying().(*types.Struct)
	return ok
}

func (f *facade) classObject(c *apiClass, o *outFile) string {
	if k := f.obj(c.Go + "_class"); k != nil {
		return f.s.qualified(k, "", o.imports)
	}
	return ""
}

var identRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// goName is a Ruby method's Go name: overdue? is Overdue, total= is SetTotal, save! is SaveBang; "" when it has none.
func goName(ruby string) string {
	switch ruby {
	case "to_s":
		return "String"
	case "to_a":
		return "Slice"
	case "==":
		return "Equal"
	case "<=>":
		return "Compare"
	case "+":
		return "Add"
	case "-":
		return "Sub"
	case "*":
		return "Mul"
	case "/":
		return "Div"
	case "[]":
		return "At"
	case "[]=":
		return "SetAt"
	}
	pre, post := "", ""
	if n, ok := strings.CutSuffix(ruby, "="); ok {
		ruby, pre = n, "Set"
	}
	ruby = strings.TrimSuffix(ruby, "?")
	if n, ok := strings.CutSuffix(ruby, "!"); ok {
		ruby, post = n, "Bang"
	}
	if !identRE.MatchString(ruby) {
		return ""
	}
	var b strings.Builder
	for _, w := range strings.Split(ruby, "_") {
		if up := strings.ToUpper(w); initialisms[up] {
			b.WriteString(up)
		} else if w != "" {
			b.WriteString(upper(w))
		}
	}
	return pre + b.String() + post
}

// initialisms are written in one case, as Go's own packages do.
var initialisms = map[string]bool{"ID": true, "URL": true, "HTML": true, "HTTP": true, "JSON": true, "XML": true, "API": true, "SQL": true, "UUID": true, "IP": true, "URI": true, "CSS": true}

func paramName(n string) string {
	var b strings.Builder
	for i, w := range strings.Split(strings.Trim(n, "_"), "_") {
		if i > 0 && w != "" {
			w = upper(w)
		}
		b.WriteString(w)
	}
	n = b.String()
	if n == "" || token.IsKeyword(n) || types.Universe.Lookup(n) != nil || n == "err" || n == "out" {
		n += "Arg"
	}
	return n
}

// writeFunc writes the wrapper of m, a method of c when it is given, or a comment saying why it has none.
func (f *facade) writeFunc(unit, name string, m apiMethod, c *apiClass) {
	o := f.file(unit)
	b := &o.body
	skip := func(why string) {
		fmt.Fprintf(b, "\n// %s has no Go wrapper: %s.\n", m.Ruby, why)
	}
	if name == "" || !unicode.IsUpper(rune(name[0])) {
		skip("its name is not a Go one")
		return
	}
	if m.Skip != "" {
		skip(m.Skip)
		return
	}
	key := unit + " " + name
	if c != nil {
		key = unit + " " + f.public(c) + "." + name
	}
	if f.taken[key] {
		skip(name + " is another method's name")
		return
	}
	f.taken[key] = true
	d := f.implDecl(m, c)
	if d == nil {
		skip("the compiler generated no function for it")
		return
	}
	fd := d.node.(*ast.FuncDecl)
	call, in, why := f.call(d, m, c, unit, o)
	if why != "" {
		skip(why)
		return
	}
	recv := ""
	if c != nil {
		recv = "(x *" + f.public(c) + ") "
	}
	safe := m.Attr // an accessor; anything else may raise after the next edit of its body, and its signature must not change then
	var res, conv string
	if r := fd.Type.Results; r != nil && len(r.List) > 0 {
		t, ok := f.goType(r.List[0].Type, unit, o)
		if !ok || len(r.List) > 1 {
			skip("Go has no plain type for " + f.src(r.List[0].Type))
			return
		}
		res, conv = t, f.toGo(r.List[0].Type, call, unit, o)
	} else {
		conv = call
	}
	label := m.Ruby
	switch {
	case c != nil:
		label = c.Ruby + "#" + m.Ruby
	case m.doc != "":
		label = m.doc
	}
	doc := fmt.Sprintf("\n// %s is %s.\n", name, label)
	head := fmt.Sprintf("func %s%s(%s)", recv, name, strings.Join(in, ", "))
	catch := f.rt("rbLibCatch", o)
	switch {
	case m.Iter, strings.HasPrefix(res, "iter."), name == "String" && len(in) == 0: // an iterator and a Stringer have no error to return: an exception panics
		fmt.Fprintf(b, "%s%s %s { return %s }\n", doc, head, res, conv)
	case safe && res == "":
		fmt.Fprintf(b, "%s%s { %s }\n", doc, head, conv)
	case safe:
		fmt.Fprintf(b, "%s%s %s { return %s }\n", doc, head, res, conv)
	case res == "":
		fmt.Fprintf(b, "%s%s (err error) {\n\tdefer %s(&err)\n\t%s\n\treturn nil\n}\n", doc, head, catch, conv)
	default:
		fmt.Fprintf(b, "%s%s (out %s, err error) {\n\tdefer %s(&err)\n\treturn %s, nil\n}\n", doc, head, res, catch, conv)
	}
}

// call is the generated function's call from m's wrapper and the wrapper's parameters, or why it cannot be written.
func (f *facade) call(d *decl, m apiMethod, c *apiClass, unit string, o *outFile) (call string, in []string, why string) {
	fd := d.node.(*ast.FuncDecl)
	params := fd.Type.Params.List
	self := "x.ruby"
	arg := self
	if c != nil && c.Value {
		arg = "*" + self
	}
	switch {
	case fd.Recv != nil && c != nil:
		call = self + "." + f.member(fd.Name.Name)
	case fd.Recv != nil:
		call = m.recv + "." + f.member(fd.Name.Name)
	default:
		if mm, ok := f.s.meth[d.objs[0]]; ok {
			call = cond(c != nil, self, m.recv) + "." + mm.name
			params = params[1:]
		} else {
			call = f.s.qualified(d.objs[0], "", o.imports)
		}
	}
	var args []string
	for i, p := range params {
		if len(p.Names) > 0 && p.Names[0].Name == "self" && i == 0 {
			args = append(args, cond(c != nil, arg, m.recv))
			continue
		}
		t, ok := f.goType(p.Type, unit, o)
		if !ok {
			return "", nil, "Go has no plain type for " + f.src(p.Type)
		}
		for _, id := range p.Names {
			n := paramName(id.Name)
			if n == "x" && c != nil {
				n = "xArg"
			}
			in = append(in, n+" "+t)
			args = append(args, f.toRuby(p.Type, n, unit, o))
		}
	}
	return call + "(" + strings.Join(args, ", ") + ")", in, ""
}

func cond(b bool, x, y string) string {
	if b {
		return x
	}
	return y
}

func (f *facade) member(n string) string {
	if e := f.s.member[n]; e != "" {
		return e
	}
	return n
}

func (f *facade) src(e ast.Expr) string { return string(f.s.src[f.s.off(e.Pos()):f.s.off(e.End())]) }

// implDecl is the function m's wrapper calls.
func (f *facade) implDecl(m apiMethod, c *apiClass) *decl {
	if !m.Direct {
		return f.s.of[f.obj(m.Go)]
	}
	for _, d := range f.s.decls {
		if d.recv == nil || d.objs[0] == nil || d.objs[0].Name() != m.Go {
			continue
		}
		if c != nil && d.recv.Name() == c.Go || c == nil && d.recv.Name() == m.meta {
			return d
		}
	}
	return nil
}

func (f *facade) writeConst(c apiName) {
	d := f.s.of[f.obj(c.Go)]
	if d == nil {
		return
	}
	g, ok := d.node.(*ast.GenDecl)
	if !ok || g.Tok != token.VAR {
		return
	}
	t := g.Specs[0].(*ast.ValueSpec).Type
	if t == nil {
		return
	}
	unit := d.unit
	o := f.file(unit)
	pub, ok := f.goType(t, unit, o)
	if !ok {
		return
	}
	n := c.Ruby[strings.LastIndex(c.Ruby, ":")+1:]
	segs := strings.Split(c.Ruby, "::")
	if len(segs) > 2 || len(segs) == 2 && unit == mainUnit {
		n = strings.Join(segs[len(segs)-2:], "")
	}
	fmt.Fprintf(&o.body, "\n// %s is %s.\nvar %s %s = %s\n", n, c.Ruby, n, pub, f.toGo(t, f.s.qualified(d.objs[0], "", o.imports), unit, o))
}

// kind is a generated type as the wrappers see it.
func kind(e ast.Expr) (string, []ast.Expr) {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name, nil
	case *ast.IndexExpr:
		if id, ok := e.X.(*ast.Ident); ok {
			return id.Name, []ast.Expr{e.Index}
		}
		if sel, ok := e.X.(*ast.SelectorExpr); ok {
			return "iter." + sel.Sel.Name, []ast.Expr{e.Index}
		}
	case *ast.IndexListExpr:
		if id, ok := e.X.(*ast.Ident); ok {
			return id.Name, e.Indices
		}
		if sel, ok := e.X.(*ast.SelectorExpr); ok {
			return "iter." + sel.Sel.Name, e.Indices
		}
	case *ast.StarExpr:
		k, a := kind(e.X)
		return "*" + k, a
	case *ast.FuncType:
		return "func", nil
	}
	return "", nil
}

var plain = map[string]string{"Integer": "int", "Float": "float64", "String": "string", "Symbol": "string", "Boolean": "bool", "any": "any"}

// classOf is the class a type names: by pointer (*Foo), by interface (FooI), or, a value class, as itself (Foo).
func (f *facade) classOf(k string) *apiClass {
	if c := f.class[k]; c != nil && c.Value {
		return c
	}
	if n, ok := strings.CutPrefix(k, "*"); ok {
		if c := f.class[n]; c != nil && !c.Module && !c.Value {
			return c // a constructor's result, for a class with subclasses
		}
		return nil
	}
	if n, ok := strings.CutSuffix(k, "I"); ok {
		if c := f.class[n]; c != nil && !c.Module && f.parent[n] {
			return c
		}
	}
	return nil
}

// optional is the class of a FooI? (*FooI) or a value class's Foo? (rbOpt[Foo]), nil in Go as a nil *Foo.
func (f *facade) optional(k string, args []ast.Expr) *apiClass {
	if k == "rbOpt" {
		return f.valueClass(args[0])
	}
	if n, ok := strings.CutPrefix(k, "*"); ok && strings.HasSuffix(n, "I") {
		return f.classOf(n)
	}
	return nil
}

// valueClass is the value class (decision 441) e names, nil for any other type.
func (f *facade) valueClass(e ast.Expr) *apiClass {
	k, _ := kind(e)
	if c := f.class[k]; c != nil && c.Value {
		return c
	}
	return nil
}

// isObject reports whether e is a class of the library or its T?: a pointer to the class's wrapper in Go.
func (f *facade) isObject(e ast.Expr) bool {
	k, args := kind(e)
	return f.classOf(k) != nil || f.optional(k, args) != nil
}

// goType is the plain Go type for a generated one.
func (f *facade) goType(e ast.Expr, unit string, o *outFile) (string, bool) {
	k, args := kind(e)
	if t := plain[k]; t != "" {
		return t, true
	}
	if c := f.classOf(k); c != nil {
		return "*" + f.publicIn(c, unit, o), true
	}
	if c := f.optional(k, args); c != nil {
		return "*" + f.publicIn(c, unit, o), true
	}
	ts := make([]string, len(args))
	for i, a := range args {
		t, ok := f.goType(a, unit, o)
		if !ok {
			return "", false
		}
		ts[i] = t
	}
	switch k {
	case "*Array":
		return "[]" + ts[0], true
	case "*Hash":
		if ts[0] != "string" && ts[0] != "int" && ts[0] != "float64" && !f.isObject(args[0]) {
			return "", false
		}
		return "map[" + ts[0] + "]" + ts[1], true
	case "rbOpt":
		return "*" + ts[0], true
	case "iter.Seq", "iter.Seq2":
		o.imports[`"iter"`] = true
		return k + "[" + strings.Join(ts, ", ") + "]", true
	case "func":
		ft := e.(*ast.FuncType)
		var ps []string
		for _, p := range ft.Params.List {
			t, ok := f.goType(p.Type, unit, o)
			if !ok {
				return "", false
			}
			ps = append(ps, t)
		}
		r := ""
		if ft.Results != nil && len(ft.Results.List) > 0 {
			t, ok := f.goType(ft.Results.List[0].Type, unit, o)
			if !ok || len(ft.Results.List) > 1 {
				return "", false
			}
			r = " " + t
		}
		return "func(" + strings.Join(ps, ", ") + ")" + r, true
	}
	if s, ok := e.(*ast.StarExpr); ok && plain[strings.TrimPrefix(k, "*")] != "" {
		t, ok := f.goType(s.X, unit, o)
		return "*" + t, ok
	}
	return "", false
}

func (f *facade) implSrc(e ast.Expr, o *outFile) string {
	d := f.s.declAt(e.Pos())
	return f.s.text(f.s.off(e.Pos()), f.s.off(e.End()), d, "", o.imports)
}

// lambda is the conversion of one element, as a function.
func (f *facade) lambda(e ast.Expr, unit string, o *outFile, toGo bool) string {
	pub, _ := f.goType(e, unit, o)
	impl := f.implSrc(e, o)
	if toGo {
		return "func(v " + impl + ") " + pub + " { return " + f.toGo(e, "v", unit, o) + " }"
	}
	return "func(v " + pub + ") " + impl + " { return " + f.toRuby(e, "v", unit, o) + " }"
}

// toGo is x, a value of generated type e, as its plain Go one.
func (f *facade) toGo(e ast.Expr, x, unit string, o *outFile) string {
	k, args := kind(e)
	if k == "any" {
		return f.rt("rbLibGo", o) + "(" + x + ")"
	}
	if t := plain[k]; t != "" {
		return t + "(" + x + ")"
	}
	if c := f.classOf(k); c != nil {
		if c.Value {
			x = f.rt("rbLibNew", o) + "(" + x + ")"
		}
		return f.publicIn(c, unit, o) + "FromRuby(" + x + ")"
	}
	if c := f.optional(k, args); c != nil {
		return f.publicIn(c, unit, o) + "FromRuby(" + f.rt(cond(c.Value, "rbLibOptObj", "rbLibDeref"), o) + "(" + x + "))"
	}
	switch k {
	case "*Array":
		return f.rt("rbLibSlice", o) + "(" + x + ", " + f.lambda(args[0], unit, o, true) + ")"
	case "*Hash":
		return f.rt("rbLibMap", o) + "(" + x + ", " + f.lambda(args[0], unit, o, true) + ", " + f.lambda(args[1], unit, o, true) + ")"
	case "rbOpt":
		return f.rt("rbLibOpt", o) + "(" + x + ", " + f.lambda(args[0], unit, o, true) + ")"
	case "iter.Seq", "iter.Seq2":
		var vs, cs []string
		for i, a := range args {
			v := "v" + strconv.Itoa(i)
			vs, cs = append(vs, v), append(cs, f.toGo(a, v, unit, o))
		}
		in := make([]string, len(args))
		for i, a := range args {
			in[i], _ = f.goType(a, unit, o)
		}
		return "func(yield func(" + strings.Join(in, ", ") + ") bool) {\n\t\tfor " + strings.Join(vs, ", ") + " := range " + x + " {\n\t\t\tif !yield(" + strings.Join(cs, ", ") + ") {\n\t\t\t\treturn\n\t\t\t}\n\t\t}\n\t}"
	case "func":
		return f.function(e.(*ast.FuncType), x, unit, o, true)
	}
	return f.rt("rbLibPtr", o) + "(" + x + ", " + f.lambda(e.(*ast.StarExpr).X, unit, o, true) + ")"
}

// toRuby is x, a plain Go value, as the generated type e.
func (f *facade) toRuby(e ast.Expr, x, unit string, o *outFile) string {
	k, args := kind(e)
	if k == "any" {
		return f.rt("rbLibAny", o) + "(" + x + ")"
	}
	if plain[k] != "" {
		return f.rt(k, o) + "(" + x + ")"
	}
	if c := f.classOf(k); c != nil {
		return cond(c.Value, "*", "") + x + ".Ruby()" // nil has no value to copy: NoMethodError, as from the first call on a nil object
	}
	if c := f.optional(k, args); c != nil {
		return f.rt(cond(c.Value, "rbLibObjOpt", "rbLibRef"), o) + "(" + x + ".Ruby())"
	}
	switch k {
	case "*Array":
		return f.rt("rbLibArray", o) + "(" + x + ", " + f.lambda(args[0], unit, o, false) + ")"
	case "*Hash":
		return f.rt(cond(f.isObject(args[0]), "rbLibObjHash", "rbLibHash"), o) + "(" + x + ", " + f.lambda(args[0], unit, o, false) + ", " + f.lambda(args[1], unit, o, false) + ")"
	case "rbOpt":
		return f.rt("rbLibSome", o) + "(" + x + ", " + f.lambda(args[0], unit, o, false) + ")"
	case "func":
		return f.function(e.(*ast.FuncType), x, unit, o, false)
	}
	return f.rt("rbLibPtr", o) + "(" + x + ", " + f.lambda(e.(*ast.StarExpr).X, unit, o, false) + ")"
}

// function wraps a block so its arguments and result cross over: toGo gives Go code a Ruby one.
func (f *facade) function(ft *ast.FuncType, x, unit string, o *outFile, toGo bool) string {
	typ := func(e ast.Expr) string {
		if toGo {
			t, _ := f.goType(e, unit, o)
			return t
		}
		return f.implSrc(e, o)
	}
	conv, back := f.toGo, f.toRuby
	if toGo {
		conv, back = f.toRuby, f.toGo
	}
	ps, as := make([]string, 0, len(ft.Params.List)), make([]string, 0, len(ft.Params.List))
	for i, p := range ft.Params.List {
		v := "a" + strconv.Itoa(i)
		ps, as = append(ps, v+" "+typ(p.Type)), append(as, conv(p.Type, v, unit, o))
	}
	call := x + "(" + strings.Join(as, ", ") + ")"
	if ft.Results == nil || len(ft.Results.List) == 0 {
		return "func(" + strings.Join(ps, ", ") + ") { " + call + " }"
	}
	r := ft.Results.List[0].Type
	return "func(" + strings.Join(ps, ", ") + ") " + typ(r) + " { return " + back(r, call, unit, o) + " }"
}
