package compiler

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Strings whose encoding is known at compile time (decisions 352, 657): binary ones, which decision 352's twins read, and
// those a literal `encode("X")` or `force_encoding("X")` names. The Go String is its bytes either way.

const (
	encBinary = "ASCII-8BIT"
	encUTF8   = "UTF-8"
)

// encInfo is one of the prelude's Encoding constants.
type encInfo struct {
	name  string
	ascii bool // ASCII bytes are ASCII characters
	dummy bool
	order int // its place in Encoding.list, which `<=>` compares equal bytes by
}

// encTable is the prelude's encodings: by constant (`Encoding::X`) and by name and alias, upper-cased.
type encTable struct {
	consts, names map[string]*encInfo
}

func (c *Compiler) encodings() *encTable {
	if c.encTab != nil {
		return c.encTab
	}
	t := &encTable{consts: map[string]*encInfo{}, names: map[string]*encInfo{}}
	const scope = "Encoding::"
	for full, k := range c.consts {
		name, ok := strings.CutPrefix(full, scope)
		call, made := k.Value.(*parser.CallNode)
		if !ok || !made || call.Name != "__new" {
			continue
		}
		args := callArgs(call)
		_, ascii := args[2].(*parser.TrueNode)
		_, dummy := args[3].(*parser.TrueNode)
		e := &encInfo{name: literalName(args[0]), ascii: ascii, dummy: dummy}
		t.consts[name] = e
		for _, alias := range strings.Split(literalName(args[1]), ",") {
			if alias != "locale" && alias != "external" && alias != "filesystem" { // what the run says
				t.names[strings.ToUpper(alias)] = e
			}
		}
	}
	for full, k := range c.consts {
		name, ok := strings.CutPrefix(full, scope)
		if alias, is := k.Value.(*parser.ConstantReadNode); ok && is && t.consts[alias.Name] != nil {
			t.consts[name] = t.consts[alias.Name]
		}
	}
	if list := c.consts[scope+"LIST__"]; list != nil {
		if arr, ok := list.Value.(*parser.ArrayNode); ok {
			for i, el := range arr.Elements {
				if r, ok := el.(*parser.ConstantReadNode); ok && t.consts[r.Name] != nil {
					t.consts[r.Name].order = i
				}
			}
		}
	}
	c.encTab = t
	return t
}

// known is e's canonical name, "" for none or a dummy encoding but UTF-16 and UTF-32, whose characters are bytes.
func (e *encInfo) known() string {
	if e == nil || e.dummy && !strings.HasPrefix(e.name, "UTF-") {
		return ""
	}
	return e.name
}

// encArg is the encoding an argument of encode or force_encoding names: a literal, an Encoding constant, or
// `s.encoding` of a String whose encoding is known. "" when only the run can say.
func (f *fctx) encArg(n parser.Node) string {
	t := f.c.encodings()
	switch n := n.(type) {
	case *parser.StringNode:
		return t.names[strings.ToUpper(n.Unescaped.Value)].known()
	case *parser.ConstantPathNode:
		if name, ok := strings.CutPrefix(strings.TrimPrefix(f.f.text(n.Location), "::"), "Encoding::"); ok {
			return t.consts[name].known()
		}
	case *parser.CallNode:
		if n.Name == "encoding" && n.Receiver != nil && len(callArgs(n)) == 0 {
			e := f.probeEnc(n.Receiver)
			if isClass(e.typ, "String") {
				return f.encSure(n.Receiver, e)
			}
		}
	}
	return ""
}

// enc is the encoding e, a String, is known to be in, "" for one read as UTF-8.
func (e expr) encoding() string {
	if e.bin {
		return encBinary
	}
	return e.enc
}

// encMarkOf is what the flow says of n's value, in the method copy being compiled.
func (f *fctx) encMarkOf(n parser.Node) encMark {
	if f.c.binNodes == nil {
		return encMark{}
	}
	return f.c.binNodes[f.encKeyOf(n)]
}

// encKeyOf names n as the walk of encodings does: with the method copy it is compiled in.
func (f *fctx) encKeyOf(n parser.Node) strKey {
	k := strKeyOf(f.f, n)
	if f.m != nil {
		k.copy = f.m.encCopy
	}
	return k
}

// withEnc is e, a String, in the encoding enc.
func (e expr) withEnc(enc string) expr {
	if enc == encBinary {
		e.bin, e.enc = true, ""
	} else {
		e.enc = enc
	}
	return e
}

// encSure is the encoding of n's String e where a wrong answer would be new: decision 352's flag on a local says only
// that every String written to it was binary, so there the flow's word is taken, which also follows what is appended.
func (f *fctx) encSure(n parser.Node, e expr) string {
	if x, ok := n.(*exprNode); ok && x.Node != nil {
		n = x.Node
	}
	if n != nil {
		if m := f.encMarkOf(n); m.enc != "" {
			return m.enc
		}
	}
	if _, ok := n.(*parser.StringNode); ok && f.f.utf8Literals() {
		return encUTF8
	}
	if e.bin && len(e.binDeps) > 0 {
		return ""
	}
	return e.encoding()
}

var magicEncoding = regexp.MustCompile(`(?i)^(?:#![^\n]*\n)?[^\n]*#[^\n]*coding[:=]\s*([\w.-]+)`)

// utf8Literals: the file's String literals are UTF-8, as they are but for a magic comment.
func (f *File) utf8Literals() bool {
	m := magicEncoding.FindSubmatch(f.Src)
	return m == nil || strings.EqualFold(string(m[1]), encUTF8) || strings.EqualFold(string(m[1]), "utf-8-unix")
}

// asciiLit is a String literal of ASCII alone, which every encoding but UTF-16 and UTF-32 agrees on.
func asciiLit(n parser.Node) bool {
	s, ok := n.(*parser.StringNode)
	return ok && isASCII(s.Unescaped.Value)
}

func (f *fctx) strNode(s string) parser.Node {
	return &exprNode{e: expr{x: goCall("String", "", strLit(s)), typ: f.cls("String")}}
}

func (f *fctx) boolNode(b bool) parser.Node {
	x := "false"
	if b {
		x = "true"
	}
	return &exprNode{e: expr{x: goCall("Boolean", "", leaf(x)), typ: f.cls("Boolean")}}
}

// encStringCall calls a class method of the prelude's String.
func (f *fctx) encStringCall(n parser.Node, name string, args ...parser.Node) expr {
	str := f.c.classes["String"]
	recv := expr{x: goExpr(classVar(str)), typ: TClass{C: str.meta}, classObj: true}
	return f.genMethodCall1(&exprNode{Node: n}, recv, name, args, nil)
}

func plainNode(e expr) parser.Node { return &exprNode{e: e} }

// encCall is a call whose answer depends on an encoding the compiler knows: a comparison across two of them, what p shows,
// a method that counts or cuts characters.
func (f *fctx) encCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if f.f == nil || f.f.isPrelude() || f.encOff {
		return expr{}, false
	}
	if block == nil {
		if e, ok := f.encShown(n, recv, name, args); ok {
			return e, true
		}
		if e, ok := f.encCompare(n, recv, name, args); ok {
			return e, true
		}
		if e, ok := f.encLookup(n, recv, name, args); ok {
			return e, true
		}
	}
	if !isClass(recv.typ, "String") || recv.encoding() == "" || recv.enc == encUTF8 {
		return expr{}, false
	}
	return f.encMethod(n, recv, name, args, block)
}

// recvNode is the node of the receiver of n, a call of name; nil when n is not written so.
func recvNode(n parser.Node, name string) parser.Node {
	if c, ok := n.(*parser.CallNode); ok && c.Name == name {
		return c.Receiver
	}
	return nil
}

// encCompares are the comparisons of two Strings that ask their encodings.
var encCompares = setOf("==", "!=", "eql?", "===", "<=>", "casecmp", "casecmp?")

// encCompare is a comparison of two Strings, or Arrays of them, whose encodings are both known and differ: equal bytes are
// then equal only when they are ASCII.
func (f *fctx) encCompare(n parser.Node, recv expr, name string, args []parser.Node) (expr, bool) {
	if order := encOrders[name] && name != "between?" && name != "clamp"; !encCompares[name] && !order || len(args) != 1 || isSplat(args[0]) {
		return expr{}, false
	}
	rn := recvNode(n, name)
	rt := stripOpt(recv.typ)
	if isClass(rt, "Array") && (name == "==" || name == "!=" || name == "eql?") {
		mine, its := f.encElem(rn), f.encElem(args[0])
		if mine == "" || its == "" || mine == its || !typeEq(f.probeType(args[0], nil), recv.typ) || !isClass(rt.(TClass).Args[0], "String") { //nolint:forcetypeassert // an Array
			return expr{}, false
		}
		f.noteAsked(n, rn, args[0])
		other := f.encStringCall(n, "__enc_others", args[0], f.boolNode(f.encCompat(mine, its)))
		return f.genMethodCall1(n, recv, name, []parser.Node{plainNode(other)}, nil), true
	}
	if !isClass(rt, "String") {
		return expr{}, false
	}
	mine := f.encSure(rn, recv)
	if mine == "" || f.encASCII(mine) && (asciiLit(rn) || asciiLit(args[0])) {
		return expr{}, false
	}
	arg := f.probeEnc(args[0])
	its := f.encSure(args[0], arg)
	if !isClass(stripOpt(arg.typ), "String") || its == "" || mine == its || asciiLit(rn) && f.encASCII(its) {
		return expr{}, false
	}
	compat := f.encCompat(mine, its)
	pair := []parser.Node{plainNode(recv), plainNode(f.genExpr(args[0], nil)), f.boolNode(compat)}
	switch name {
	case "==", "===", "eql?", "!=":
		f.noteAsked(n, rn, args[0])
		e := f.encStringCall(n, "__enc_eq", pair...)
		if name == "!=" {
			e.x = &ast.UnaryExpr{Op: token.NOT, X: xOf(e)}
		}
		return e, true
	}
	if isOpt(recv.typ) || isOpt(arg.typ) {
		return expr{}, false
	}
	f.noteAsked(n, rn, args[0])
	if name == "<=>" || encOrders[name] {
		order := "1"
		if f.encOrder(mine) < f.encOrder(its) {
			order = "-1"
		}
		twin := map[string]string{"<=>": "__enc_cmp", "<": "__enc_lt", ">=": "__enc_lt", ">": "__enc_gt", "<=": "__enc_gt"}[name]
		e := f.encStringCall(n, twin, append(pair, &exprNode{e: expr{x: goCall("Integer", "", leaf(order)), typ: f.cls("Integer")}})...)
		if name == "<=" || name == ">=" {
			e.x = &ast.UnaryExpr{Op: token.NOT, X: xOf(e)}
		}
		return e, true
	}
	return f.encStringCall(n, map[string]string{"casecmp": "__enc_casecmp", "casecmp?": "__enc_casecmp_q"}[name], pair...), true
}

func (f *fctx) encOrder(enc string) int { return f.c.encodings().names[strings.ToUpper(enc)].order }

func (f *fctx) encASCII(enc string) bool { return f.c.encodings().names[strings.ToUpper(enc)].ascii }

func (f *fctx) encCompat(a, b string) bool { return f.encASCII(a) && f.encASCII(b) }

// encElem is the encoding of every String the container n holds, "" when they differ or are not known.
func (f *fctx) encElem(n parser.Node) string {
	if n == nil {
		return ""
	}
	return f.encMarkOf(n).elem
}

func (f *fctx) encKey(n parser.Node) string {
	if n == nil {
		return ""
	}
	return f.encMarkOf(n).key
}

// encLookups look one String up among a container's.
var encLookups = map[string]map[string]bool{
	"Array": setOf("include?", "member?", "index", "find_index", "rindex", "count", "delete", "any?", "none?", "one?", "all?"),
	"Hash":  setOf("[]", "key?", "has_key?", "include?", "member?", "delete", "dig", "key", "value?", "has_value?", "values_at", "slice", "except"),
}

// encSetOps are the Array methods whose answer holds none of the argument's elements.
var encSetOps = setOf("-", "&", "difference", "intersection", "intersect?")

// encLookup looks Strings up among Strings of another encoding, where only an ASCII one can be found.
func (f *fctx) encLookup(n parser.Node, recv expr, name string, args []parser.Node) (expr, bool) {
	rc, ok := recv.typ.(TClass)
	if !ok || f.c.binNodes == nil || len(args) == 0 {
		return expr{}, false
	}
	rn := recvNode(n, name)
	kind := rc.C.RubyName
	mine := f.encElem(rn)
	if kind == "Hash" && !encValueAsks[name] {
		mine = f.encKey(rn)
	}
	switch many := encKeysAsks[name] || name == "fetch" && len(args) == 2; {
	case mine == "":
		return expr{}, false
	case kind == "Array" && encSetOps[name] && len(args) == 1:
		its := f.encElem(args[0])
		if its == "" || its == mine || !typeEq(f.probeType(args[0], nil), recv.typ) || !isClass(rc.Args[0], "String") {
			return expr{}, false
		}
		f.noteAsked(n)
		other := f.encStringCall(n, "__enc_others", args[0], f.boolNode(f.encCompat(mine, its)))
		return f.genMethodCall1(n, recv, name, []parser.Node{plainNode(other)}, nil), true
	case !encLookups[kind][name] && (kind != "Hash" || name != "fetch"), len(args) != 1 && !many, name == "fetch" && !many: // a fetch without a default names the key it did not find
		return expr{}, false
	}
	asked := args
	if name == "fetch" {
		asked = args[:1]
	}
	out := slices.Clone(args)
	found := false
	for i, a := range asked {
		if asciiLit(a) {
			continue
		}
		if isSplat(a) {
			return expr{}, false
		}
		arg := f.probeEnc(a)
		its := f.encSure(a, arg)
		if its == "" || !isClass(arg.typ, "String") {
			return expr{}, false
		}
		if its != mine {
			found = true
			out[i] = plainNode(f.genMethodCall1(&exprNode{Node: n}, f.genExpr(a, nil), "__enc_other", []parser.Node{f.boolNode(f.encCompat(mine, its))}, nil))
		}
	}
	if !found {
		return expr{}, false
	}
	f.noteAsked(n)
	return f.genMethodCall1(n, recv, name, out, nil), true
}

// encShown is p, pp and inspect of what holds a String of a known encoding: MRI shows its bytes past ASCII as escapes.
func (f *fctx) encShown(n parser.Node, recv expr, name string, args []parser.Node) (expr, bool) {
	switch name {
	case "p", "pp":
		if e := f.resolve(recv.typ, name); e == nil || e.M.Owner == nil || e.M.Owner.RubyName != "Kernel" || len(args) == 0 {
			return expr{}, false
		}
		if len(args) == 1 && f.probeEnc(args[0]).bin && name == "p" { // __bin_p's
			return expr{}, false
		}
		shown, found := make([]parser.Node, len(args)), false
		for i, a := range args {
			shown[i] = a
			if x, ok := f.encShow(a); ok {
				shown[i], found = x, true
			}
		}
		if !found {
			return expr{}, false
		}
		if f.unread == n {
			return f.genMethodCall1(n, recv, name, shown, nil), true
		}
		if len(args) != 1 || pDynamic(args) {
			return expr{}, false
		}
		v := f.valueOf(f.genExpr(args[0], nil)) // pp's value
		v.x, v.lit, v.view = f.pinX(f.materialize(v)), false, nil
		if x, ok := f.encShow(&exprNode{Node: args[0], e: v}); ok {
			saved := f.unread
			f.unread = n
			f.emitExprStmt(n, f.genMethodCall1(n, recv, name, []parser.Node{x}, nil))
			f.unread = saved
		}
		v.done = true
		return v, true
	case "inspect":
		if enc := recv.encoding(); len(args) == 0 && isOpt(recv.typ) && isClass(stripOpt(recv.typ), "String") && enc != "" && enc != encUTF8 {
			if enc == encBinary {
				return f.encStringCall(n, "__bin_inspect_opt", plainNode(recv)), true
			}
			return f.encStringCall(n, "__enc_inspect_opt", plainNode(recv), f.strNode(enc)), true
		}
	}
	return expr{}, false
}

func (f *fctx) probeEnc(n parser.Node) expr {
	var e expr
	f.probe(func() { e = f.genExpr(n, nil) })
	return e
}

// encShow is n with each String in it whose encoding is known replaced by what p shows of it; false when it holds none.
func (f *fctx) encShow(n parser.Node) (parser.Node, bool) {
	list := func(elems []parser.Node) ([]parser.Node, bool) {
		out, found := slices.Clone(elems), false
		for i, el := range elems {
			if x, ok := f.encShow(el); ok {
				out[i], found = x, true
			}
		}
		return out, found
	}
	switch n := n.(type) {
	case *parser.StringNode, *parser.IntegerNode, *parser.SymbolNode, *parser.NilNode, *parser.LambdaNode, *parser.SplatNode, *parser.AssocSplatNode, *parser.BlockArgumentNode, nil:
		return nil, false
	case *parser.ArrayNode:
		if out, ok := list(n.Elements); ok {
			return &parser.ArrayNode{Location: parser.Location{}, Elements: out}, true
		}
		return nil, false
	case *parser.HashNode:
		if out, ok := list(n.Elements); ok {
			return &parser.HashNode{Location: parser.Location{}, Elements: out}, true
		}
		return nil, false
	case *parser.KeywordHashNode:
		if out, ok := list(n.Elements); ok {
			return &parser.HashNode{Location: parser.Location{}, Elements: out}, true
		}
		return nil, false
	case *parser.AssocNode:
		if out, ok := list([]parser.Node{n.Key, n.Value}); ok {
			c := *n
			c.Key, c.Value = out[0], out[1]
			return &c, true
		}
		return nil, false
	}
	e := f.probeEnc(n)
	enc := e.encoding()
	switch t := stripOpt(e.typ); {
	case isClass(t, "String") && enc != "" && enc != encUTF8:
		if enc == encBinary {
			return plainNode(f.encStringCall(n, "__bin_show", n)), true
		}
		if isOpt(e.typ) {
			return plainNode(f.encStringCall(n, "__enc_shown_opt", n, f.strNode(enc))), true
		}
		return plainNode(f.genMethodCall1(&exprNode{Node: n}, f.genExpr(n, nil), "__enc_shown", []parser.Node{f.strNode(enc)}, nil)), true
	case isAny(e.typ): // `xs[0]` of an Array of anything whose Strings are all in one
		if m := f.encMarkOf(unwrapNode(n)); m.foreign() {
			if m.enc == encBinary {
				return plainNode(f.encStringCall(n, "__bin_show", n)), true
			}
			return plainNode(f.encStringCall(n, "__enc_show", n, f.strNode(m.enc))), true
		}
	case isOpt(e.typ):
	case isClass(t, "Array"):
		if enc = f.encElem(unwrapNode(n)); enc != "" && enc != encUTF8 && holdsPlainString(t) {
			if enc == encBinary {
				return plainNode(f.genMethodCall1(&exprNode{Node: n}, f.genExpr(n, nil), "__bin_shown", nil, nil)), true
			}
			return plainNode(f.genMethodCall1(&exprNode{Node: n}, f.genExpr(n, nil), "__enc_shown", []parser.Node{f.strNode(enc)}, nil)), true
		}
	case isClass(t, "Hash"):
		return f.encShowHash(n)
	}
	return nil, false
}

// encShowHash is encShow of a value that is a Hash.
func (f *fctx) encShowHash(n parser.Node) (parser.Node, bool) {
	known := func(enc string) string {
		if enc == encUTF8 {
			return ""
		}
		return enc
	}
	key, enc := known(f.encKey(unwrapNode(n))), known(f.encElem(unwrapNode(n)))
	if key == "" && enc == "" {
		return nil, false
	}
	name, args := "__enc_shown", []parser.Node{f.strNode(key), f.strNode(enc)}
	if (key == "" || key == encBinary) && (enc == "" || enc == encBinary) {
		name, args = "__bin_shown", []parser.Node{f.boolNode(key != ""), f.boolNode(enc != "")}
	}
	return plainNode(f.genMethodCall1(&exprNode{Node: n}, f.genExpr(n, nil), name, args, nil)), true
}

func unwrapNode(n parser.Node) parser.Node {
	if x, ok := n.(*exprNode); ok && x.Node != nil {
		return x.Node
	}
	return n
}

// holdsPlainString: an Array type whose elements may be Strings themselves, not pairs or Arrays of them.
func holdsPlainString(t Type) bool {
	c, ok := t.(TClass)
	return ok && len(c.Args) == 1 && (isClass(stripOpt(c.Args[0]), "String") || isAny(c.Args[0]))
}

// encSafe answer the same whatever the encoding: they read bytes, or never look at a character past ASCII.
var encSafe = setOf("to_s", "to_str", "itself", "freeze", "frozen?", "dup", "clone", "+@", "-@", "b", "bytes", "bytesize", "byteslice", "bytesplice", "getbyte", "setbyte",
	"each_byte", "byteindex", "byterindex", "unpack", "unpack1", "empty?", "hash", "==", "!=", "===", "eql?", "equal?", "<=>", "<", ">", "<=", ">=", "between?", "object_id", "__id__",
	"is_a?", "kind_of?", "instance_of?", "nil?", "class", "respond_to?", "force_encoding", "sum", "crypt", "+", "*", "%", "<<", "concat", "replace", "append_as_bytes", "clear",
	"start_with?", "end_with?", "delete_prefix", "delete_suffix", "ascii_only?", "to_i", "to_f", "to_r", "to_c", "hex", "oct", "tap", "then", "yield_self", "!", "instance_variable_get", "to_sym", "intern", "include?", "method", "send", "public_send", "display", "encode")

// encBinSafe are safe too on a binary String read byte by byte or as text.
var encBinSafe = setOf("strip", "lstrip", "rstrip", "chomp", "split", "lines", "each_line", "partition", "rpartition", "succ", "next", "scan", "sub", "gsub", "match", "match?", "=~", "!~", "slice", "scrub", "undump")

// encChars are the methods that run on __enc_in's String and whose answer __enc_out gives the bytes back.
var encChars = setOf("center", "chars", "chop", "chomp", "chr", "count", "delete", "index", "rindex", "lines", "ljust", "rjust", "lstrip", "rstrip", "strip", "partition", "rpartition",
	"reverse", "slice", "[]", "split", "squeeze", "tr", "tr_s", "sub", "gsub", "scan", "grapheme_clusters")

// encCases map only ASCII letters in most encodings; the ones that map more are left to a warning.
var encCases = setOf("upcase", "downcase", "capitalize", "swapcase", "casecmp", "casecmp?")

// encJoins take a String that must fit the receiver's encoding: MRI raises where both hold characters past ASCII.
var encJoins = setOf("+", "start_with?", "end_with?", "include?", "index", "rindex", "center", "ljust", "rjust", "tr", "tr_s", "count", "delete", "split", "partition", "rpartition", "sub", "gsub", "delete_prefix", "delete_suffix")

// encMethod is a String method on a receiver in a known encoding. Decision 352's twins keep the binary calls they have.
func (f *fctx) encMethod(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	enc := recv.encoding()
	rn := recvNode(n, name)
	sure := f.encSure(rn, recv) == enc
	e := f.resolve(recv.typ, name)
	if !sure || e == nil || e.M.File == nil || !e.M.File.isPrelude() {
		return expr{}, false
	}
	node := &exprNode{Node: n}
	if len(args) > 0 && encJoins[name] && block == nil {
		if x, ok := f.encJoined(n, recv, enc, name, args); ok {
			return x, true
		}
	}
	plain := len(args) == 0 && block == nil
	switch {
	case enc == encBinary && name == "slice" && block == nil:
		return f.genMethodCall(n, recv, "[]", args, nil), true
	case name == "encode" && block == nil:
		return f.encEncode(node, recv, enc, args)
	case enc == encBinary && name == "dump" && plain:
		return f.genMethodCall1(node, recv, "__bin_dump", nil, nil), true
	case (name == "codepoints" || name == "each_codepoint") && plain:
		return f.genMethodCall1(node, recv, "__enc_codepoints", []parser.Node{f.strNode(enc)}, nil), true
	case encSafe[name], enc == encBinary && (encBinSafe[name] || f.binTwinNamed(name)):
		return expr{}, false
	case plain:
		if x, ok := f.encPlain(n, recv, enc, name); ok {
			return x, true
		}
	}
	return f.encByChar(n, recv, enc, name, args, block)
}

// encByChar is a call that runs on the String's characters, or reads its bytes as UTF-8 with a warning.
func (f *fctx) encByChar(n parser.Node, recv expr, enc, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if encCases[name] && len(args) == 0 && block == nil && enc != encBinary && enc != "US-ASCII" && f.encASCII(enc) {
		f.warn(n, "%s of a String in %s changes only its ASCII letters, where Ruby may change others (decision 657); convert it with encode(\"UTF-8\") first", name, enc)
	}
	if block == nil {
		if name == "slice" {
			name = "[]"
		}
		if x, ok := f.encChar(n, recv, enc, name, args); ok {
			return x, true
		}
	}
	if enc != encBinary {
		f.warn(n, "%s of a String in %s reads its bytes as UTF-8, where Ruby reads %s characters (decision 657); convert it with encode(\"UTF-8\") first", name, enc, enc)
	}
	return expr{}, false
}

// encJoined is a call whose arguments must fit the receiver's encoding, with the check MRI makes.
func (f *fctx) encJoined(n parser.Node, recv expr, enc, name string, args []parser.Node) (expr, bool) {
	checked, ok := f.encJoin(&recv, enc, args)
	if !ok {
		return expr{}, false
	}
	f.encOff = true
	defer func() { f.encOff = false }()
	if x, ok := f.encChar(n, recv, enc, name, checked); ok {
		return x, true
	}
	return f.genMethodCall1(n, recv, name, checked, nil), true
}

// binByte is the Integer a appended to the String at recv, as the one byte it is when recv is binary.
func (f *fctx) binByte(recv, a parser.Node, name string) (ast.Expr, bool) {
	if recv == nil || f.f.isPrelude() || name == "append_as_bytes" || isSplat(a) || !isClass(f.probeType(a, nil), "Integer") {
		return nil, false
	}
	if f.binNoting() {
		if f.c.binNote.ints == nil {
			f.c.binNote.ints = map[strKey]bool{}
		}
		f.c.binNote.made = true // the String may be a String.new, which is binary
		f.c.binNote.ints[strKeyOf(f.f, recv)], f.c.binNote.ints[strKeyOf(f.f, a)] = false, true
	}
	if f.encMarkOf(recv).enc != encBinary {
		return nil, false
	}
	return callOf(ast.NewIdent("rbBinByte"), xOf(f.genExpr(a, f.cls("Integer")))), true
}

// encPlain is a call without arguments or a block whose answer is not a String's own characters back.
func (f *fctx) encPlain(n parser.Node, recv expr, enc, name string) (expr, bool) {
	node := &exprNode{Node: n}
	named := func(twin string) expr {
		return f.genMethodCall1(node, recv, twin, []parser.Node{f.strNode(enc)}, nil)
	}
	switch name {
	case "length", "size":
		return named("__enc_length"), true
	case "ord", "inspect", "encoding":
		return named("__enc_" + name), true
	case "valid_encoding?":
		return named("__enc_valid"), true
	case "chars":
		f.noteFact(n, encNote{fact: binElems})
		return named("__enc_chars"), true
	case "each_char", "each_grapheme_cluster":
		f.noteFact(n, encNote{fact: binElems})
		return f.genMethodCall1(node, named("__enc_chars"), "each", nil, nil), true
	case "dump":
		if f.encASCII(enc) {
			return f.genMethodCall1(node, recv, "__bin_dump", nil, nil), true
		}
	}
	return expr{}, false
}

// binTwinNamed: decision 352 has its own twin of name, whatever its arguments.
func (f *fctx) binTwinNamed(name string) bool {
	str := f.c.classes["String"]
	base := "__bin_" + overloadBase(name)
	for _, suffix := range []string{"", "_regexp", "_block", "_enum"} {
		if str.lookup(base+suffix) != nil {
			return true
		}
	}
	return false
}

// encChar runs a method that cuts characters on the receiver's characters, each as one of UTF-8's.
func (f *fctx) encChar(n parser.Node, recv expr, enc, name string, args []parser.Node) (expr, bool) {
	if !encChars[name] && !encCases[name] || enc == encBinary && (encBinSafe[name] || f.binTwinNamed(name)) {
		return expr{}, false
	}
	mapped := make([]parser.Node, len(args))
	keeps := true
	for i, a := range args {
		if isSplat(a) {
			return expr{}, false
		}
		if _, kw := a.(*parser.KeywordHashNode); kw {
			return expr{}, false
		}
		x := f.probeEnc(a)
		if !isClass(x.typ, "String") {
			if t := stripOpt(x.typ); name == "[]" && len(args) == 2 && !f.encASCII(enc) && (isAny(t) || isOpt(x.typ) && f.lenient() && isClass(t, "Integer")) {
				// parser's `@slice_source[start, length]`: positions, as no Regexp matches a UTF-16 or UTF-32 String
				mapped[i] = plainNode(expr{x: f.coerce(a, f.genExpr(a, nil), f.cls("Integer")), typ: f.cls("Integer")})
				continue
			}
			if !isClass(x.typ, "Integer") && !isClass(x.typ, "Range") {
				return expr{}, false
			}
			mapped[i] = a
			continue
		}
		if keeps = keeps && (asciiLit(a) || f.encSure(a, x) == enc); asciiLit(a) {
			mapped[i] = a
			continue
		}
		mapped[i] = plainNode(f.genMethodCall1(&exprNode{Node: a}, f.genExpr(a, nil), "__enc_in", []parser.Node{f.strNode(enc)}, nil))
	}
	node := &exprNode{Node: n}
	back := []parser.Node{f.strNode(enc)}
	in := f.genMethodCall1(node, recv, "__enc_in", back, nil)
	saved := f.encOff
	f.encOff = true
	out := f.genMethodCall(node, in, name, mapped, nil)
	f.encOff = saved
	switch t := stripOpt(out.typ); {
	case isClass(out.typ, "String"):
		out = f.genMethodCall1(node, out, "__enc_out", back, nil)
	case isClass(t, "String"):
		out = f.encStringCall(n, "__enc_out_opt", plainNode(out), back[0])
	case isClass(out.typ, "Array"):
		f.noteFact(n, encNote{fact: binElems})
		return f.encStringCall(n, "__enc_outs", plainNode(out), back[0]), true
	default:
		return out, true
	}
	f.noteFact(n, f.keepsNote(args))
	if keeps {
		out = out.withEnc(enc)
	}
	return out, true
}

// encJoin checks the arguments whose encoding is known to be another than the receiver's, false when there are none.
func (f *fctx) encJoin(recv *expr, enc string, args []parser.Node) ([]parser.Node, bool) {
	out := slices.Clone(args)
	found := false
	for i, a := range args {
		if isSplat(a) || asciiLit(a) && f.encASCII(enc) {
			continue
		}
		x := f.probeEnc(a)
		its := f.encSure(a, x)
		if !isClass(x.typ, "String") || its == "" || its == enc {
			continue
		}
		if !found {
			recv.x = f.pinX(f.materialize(*recv))
			recv.lit = false
		}
		found = true
		out[i] = plainNode(f.genMethodCall1(&exprNode{Node: a}, f.genExpr(a, nil), "__enc_ok", []parser.Node{plainNode(expr{x: recv.x, typ: recv.typ}), f.strNode(its), f.strNode(enc)}, nil))
	}
	return out, found
}

// encEncode is encode with the encoding it reads from, which a String does not say itself.
func (f *fctx) encEncode(n parser.Node, recv expr, enc string, args []parser.Node) (expr, bool) {
	at := slices.IndexFunc(args, func(a parser.Node) bool { _, kw := a.(*parser.KeywordHashNode); return kw })
	if at < 0 {
		at = len(args)
	}
	if at != 1 || isSplat(args[0]) {
		return expr{}, false
	}
	to := f.encArg(args[0])
	out := f.genMethodCall1(n, recv, "encode", slices.Insert(slices.Clone(args), 1, f.strNode(enc)), nil)
	if isClass(out.typ, "String") {
		out.bin, out.binDeps = false, nil
		out = out.withEnc(to)
	}
	if x, ok := n.(*exprNode); ok && to != "" {
		f.noteFact(x.Node, encNote{fact: binAlways, enc: to})
	}
	return out, true
}

// encResult is a String method's String answer with the encoding its call gives it: the one encode or force_encoding
// names, or the receiver's.
func (f *fctx) encResult(n parser.Node, m *Method, recv expr, args []parser.Node, block parser.Node, out expr) expr {
	call, ok := n.(*parser.CallNode)
	if !ok || m.File == nil || !m.File.isPrelude() || f.f == nil || f.f.isPrelude() || !isClass(stripOpt(recv.typ), "String") {
		return out
	}
	enc := recv.encoding()
	switch {
	case call.Name == "force_encoding" && len(args) == 1, call.Name == "encode" && encodeTo(args) != nil:
		return out.withEnc(f.encArg(args[0]))
	case enc == "", block != nil:
		return out
	case m.binary == 2, call.Name == "encode":
	case encKeeps[call.Name]:
		for _, a := range args {
			if !asciiLit(a) {
				if x := f.probeEnc(a); isClass(stripOpt(x.typ), "String") && x.encoding() != enc {
					return out
				}
			}
		}
	case call.Name == "+" && len(args) == 1:
		if !asciiLit(args[0]) && f.probeEnc(args[0]).encoding() != enc {
			return out
		}
	default:
		return out
	}
	out = out.withEnc(enc)
	out.binDeps = recv.binDeps
	return out
}

// encRewrite is a call written another way before its receiver is evaluated: inspect of a container whose Strings show as
// p shows them, and `a.hash == b.hash` of two Strings, which asks what `a.eql?(b)` does.
func (f *fctx) encRewrite(n *parser.CallNode) *parser.CallNode {
	if n.Receiver == nil || n.IsSAFE_NAVIGATION() || n.Block != nil || f.f == nil || f.f.isPrelude() {
		return n
	}
	args := callArgs(n)
	switch {
	case (n.Name == "inspect" || n.Name == "to_s") && len(args) == 0:
		if x, ok := f.encShowIn(n.Receiver); ok {
			c := *n
			c.Name, c.Receiver = "inspect", x
			return &c
		}
	case (n.Name == "==" || n.Name == "!=" || n.Name == "eql?") && len(args) == 1:
		a, b := hashedBy(n.Receiver), hashedBy(args[0])
		if a == nil || b == nil {
			return n
		}
		x, y := f.probeEnc(a), f.probeEnc(b)
		if m, i := f.encSure(a, x), f.encSure(b, y); !isClass(x.typ, "String") || !isClass(y.typ, "String") || m == "" || i == "" || m == i {
			return n
		}
		c := *n
		c.Receiver, c.Arguments = a, &parser.ArgumentsNode{Location: n.Arguments.Location, Arguments: []parser.Node{b}}
		return &c
	}
	return n
}

// hashedBy is x of `x.hash`, else nil.
func hashedBy(n parser.Node) parser.Node {
	if c, ok := n.(*parser.CallNode); ok && c.Name == "hash" && len(callArgs(c)) == 0 && !c.IsSAFE_NAVIGATION() {
		return c.Receiver
	}
	return nil
}

// encShowIn is encShow of a container.
func (f *fctx) encShowIn(n parser.Node) (parser.Node, bool) {
	switch n.(type) {
	case *parser.ArrayNode, *parser.HashNode:
	default:
		if m := f.encMarkOf(n); m.elem == "" && m.key == "" {
			return nil, false
		}
		if t := f.probeType(n, nil); !isClass(t, "Array") && !isClass(t, "Hash") {
			return nil, false
		}
	}
	return f.encShow(n)
}

// encEachChar is `s.each_char { }` on a String of a known encoding, as a loop over its characters.
func (f *fctx) encEachChar(n *parser.CallNode) *parser.CallNode {
	if n.Name != "each_char" || n.Receiver == nil || n.Block == nil || n.IsSAFE_NAVIGATION() || len(callArgs(n)) != 0 || f.f.isPrelude() {
		return n
	}
	r := f.probeEnc(n.Receiver)
	if !isClass(r.typ, "String") || r.enc == "" || r.enc == encUTF8 {
		return n
	}
	c := *n
	c.Name = "each"
	c.Receiver = plainNode(f.genMethodCall1(&exprNode{Node: n}, f.genExpr(n.Receiver, nil), "__enc_chars", []parser.Node{f.strNode(r.enc)}, nil))
	return &c
}
