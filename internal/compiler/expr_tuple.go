package compiler

import (
	"fmt"
	"go/ast"
	"strconv"
	"strings"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// tupleTypes is decision 22's rule for a literal of these element types with nothing expected: two or three, not all
// of one type, none nil or untyped, and no class they all are (`[Sub.new, Base.new]` is an Array[Base]). Code
// generation and the type graph both ask it.
func tupleTypes(ts []Type) bool {
	if len(ts) < 2 || len(ts) > 3 {
		return false
	}
	same := true
	for _, t := range ts {
		if t == nil || isNil(t) || isAny(t) {
			return false
		}
		same = same && typeEq(t, ts[0])
	}
	return !same && isAny(joinOrAny(ts))
}

// tupleLiteral turns a literal with mixed element types into a tuple.
func (f *fctx) tupleLiteral(n parser.Node, elems []expr) (expr, bool) {
	ts := make([]Type, len(elems))
	for i, e := range elems {
		ts[i] = e.typ
	}
	if !tupleTypes(ts) {
		return expr{}, false
	}
	codes := make([]string, len(elems))
	for i, e := range elems {
		codes[i] = f.coerce(n, e, e.typ)
	}
	tt := TTuple{Elems: ts}
	return expr{x: &ast.CompositeLit{Type: goExpr(f.c.goType(tt)), Elts: []ast.Expr{goExpr(strings.Join(codes, ", "))}}, typ: tt}, true
}

// tupleAsArray reports an Array method a tuple answers on the Array of its fields: any in gem code, else one that
// neither changes the receiver nor iterates (decision 241).
func (f *fctx) tupleAsArray(name string) bool {
	e := f.c.classes["Array"].lookup(name)
	return e != nil && (f.lenient() || !tupleMutators[name] && !strings.HasSuffix(name, "!") && !e.M.Iterator)
}

// literalTupleIter: an iterator (`[1.0, 42].each { ... }` as a value) on a literal tuple runs on the Array of its
// fields, which nothing else holds, so no copy can be told apart from the receiver (decision 241).
func (f *fctx) literalTupleIter(n parser.Node, name string) bool {
	call, ok := n.(*parser.CallNode)
	if !ok {
		return false
	}
	if _, lit := call.Receiver.(*parser.ArrayNode); !lit {
		return false
	}
	e := f.c.classes["Array"].lookup(name)
	return e != nil && e.M.Iterator && !tupleMutators[name] && !strings.HasSuffix(name, "!")
}

// tupleArray is a tuple's fields as an Array of their join (untyped when mixed).
func (f *fctx) tupleArray(n parser.Node, recv expr, tt TTuple) expr {
	code := goRender(f.pinSimple(recv.src()))
	et := joinOrAny(tt.Elems)
	parts := make([]string, len(tt.Elems))
	for i, t := range tt.Elems {
		parts[i] = f.coerce(n, expr{x: selX(goExpr(code), "F"+strconv.Itoa(i)), typ: t}, et)
	}
	return expr{x: arrayLit(f.c.goType(et), parts), typ: TClass{C: f.c.classes["Array"], Args: []Type{et}}}
}

// tupleMutators are Array methods that change the receiver: on a tuple they would change a copy of its fields, so only
// gem code (decision 227) gets them; the rest answer on that copy anywhere (decision 241).
var tupleMutators = map[string]bool{"<<": true, "[]=": true, "push": true, "append": true, "pop": true, "shift": true,
	"unshift": true, "prepend": true, "insert": true, "delete": true, "delete_at": true, "delete_if": true, "keep_if": true,
	"clear": true, "concat": true, "replace": true, "fill": true}

// tupleField is the field a call on a tuple reads as itself: `t[i]` with a literal index in range, and `first` and
// `last` without arguments (first(n) answers an Array of the fields). Code generation reads the field and the type
// graph takes its type (decisions 22, 579).
func tupleField(tt TTuple, name string, args []parser.Node, block bool) (int, bool) {
	if block || len(tt.Elems) == 0 {
		return 0, false
	}
	switch name {
	case "[]":
		if len(args) == 1 {
			if in, ok := args[0].(*parser.IntegerNode); ok && in.Value >= 0 && int(in.Value) < len(tt.Elems) {
				return int(in.Value), true
			}
		}
	case "first":
		return 0, len(args) == 0
	case "last":
		return len(tt.Elems) - 1, len(args) == 0
	}
	return 0, false
}

func (f *fctx) tupleCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr {
	tt := recv.typ.(TTuple)
	noArgs, oneArg := len(args) == 0 && block == nil, len(args) == 1 && block == nil
	if i, ok := tupleField(tt, name, args, block != nil); ok {
		return expr{x: selX(xOf(recv), "F"+strconv.Itoa(i)), typ: tt.Elems[i]}
	}
	switch name {
	case "[]":
		f.errorf(n, "tuple index must be a literal in range")
	case "to_s", "inspect":
		return expr{x: methodCall(xOf(recv), goMethodName(name)), typ: f.cls("String")}
	case "to_a": // the fields as an Array, joined (decision 241)
		if noArgs {
			return f.tupleArray(n, recv, tt)
		}
	case "to_json":
		return expr{x: methodCall(xOf(recv), "ToJson", goExpr(strings.Join(f.jsonArgs(args), ", "))), typ: f.cls("String")}
	case "<=>":
		if oneArg {
			a := f.genExpr(args[0], recv.typ)
			return expr{x: methodCall(xOf(recv), "Op_cmp", f.coerceX(args[0], a, recv.typ)), typ: f.cls("Integer")}
		}
	case "==":
		if oneArg {
			a := f.genExpr(args[0], nil)
			code := a.src() // the same tuple type compares field-wise, without converting
			if !typeEq(a.typ, recv.typ) {
				code = f.coerce(args[0], a, TAny{})
			}
			return expr{x: methodCall(xOf(recv), "Op_eq", goExpr(code)), typ: f.cls("Boolean")}
		}
	case "pack": // a mixed literal like [str, n].pack("a4N") is a tuple; rbPack takes its fields as one []any (decision 138)
		if oneArg {
			code := goRender(f.pinSimple(recv.src())) // the receiver first, as Ruby evaluates it, then the format
			str := f.cls("String")
			format := f.coerce(args[0], f.genExpr(args[0], str), str)
			fields := make([]string, len(tt.Elems))
			for i := range tt.Elems {
				fields[i] = fmt.Sprintf("%s.F%d", code, i)
			}
			return expr{x: goCall("String", "", goCall("rbPack", "", &ast.CompositeLit{Type: &ast.ArrayType{Elt: ast.NewIdent("any")}, Elts: []ast.Expr{goExpr(strings.Join(fields, ", "))}}, goCall("string", "", goExpr(format)))), typ: str}
		}
	}
	if e := f.c.classes["Object"].lookup(name); e != nil && !untypedIntrinsics[name] {
		return f.callEntry(n, e, recv, args, block) // Kernel's, with the tuple as Self
	}
	if f.tupleAsArray(name) || f.literalTupleIter(n, name) {
		// a gem's `[timeout, 0.0].max`, `pair.second`: the Array of the tuple's fields, joined (untyped when mixed), whose
		// method answers as MRI's Array does (decision 227)
		return f.genMethodCall(n, f.tupleArray(n, recv, tt), name, args, block)
	}
	f.errorf(n, "undefined method %s for tuple %s", name, tt)
	return expr{}
}
