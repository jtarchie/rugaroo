package compiler

import (
	"go/ast"
	goparser "go/parser"
	"go/printer"
	"go/token"
	"strings"
	"sync"

	parser "github.com/jtarchie/go-ruby-prism/parser"
)

// legacyOpBodies predate reading bodies as Go: arith ones fold when both sides are constant; their float64 is trusted.
var legacyOpBodies = map[string]bool{
	"self + other": true, "self - other": true, "self / other": true, "Float(float64(self * other))": true,
	"Boolean(self < other)": false, "Boolean(self <= other)": false, "Boolean(self > other)": false, "Boolean(self >= other)": false,
	"Boolean(self == other)": false,
}

// opTemplate is a primitive operator's %x{} body as Go, parsed once per process.
type opTemplate struct {
	x     ast.Expr
	arith bool
	bool  bool // the value is Go's untyped bool, which a caller's := would type bool, not Boolean
}

var opTemplates sync.Map // body -> *opTemplate, nil when the body cannot be inlined

func opTemplateOf(body string) *opTemplate {
	if t, ok := opTemplates.Load(body); ok {
		return t.(*opTemplate)
	}
	t := parseOpTemplate(body)
	opTemplates.Store(body, t)
	return t
}

// parseOpTemplate keeps only exported free names: a Ruby local is lower case, so it can shadow a package or helper, not those.
func parseOpTemplate(body string) *opTemplate {
	x, err := goparser.ParseExpr(body)
	if err != nil {
		return nil
	}
	arith, legacy := legacyOpBodies[body]
	var self, other *ast.Ident
	ok := true
	ast.Inspect(x, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			ok = ok && n.Op != token.LAND && n.Op != token.LOR // a call evaluates other; || and && might skip it (Ruby's `true | f` calls f)
		case nil, *ast.UnaryExpr, *ast.ParenExpr, *ast.CallExpr, *ast.BasicLit:
		case *ast.Ident:
			switch {
			case n.Name == "self" && self == nil:
				self = n
			case n.Name == "other" && other == nil:
				other = n
			case n.Name == "self" || n.Name == "other" || !legacy && !ast.IsExported(n.Name):
				ok = false
			}
		default:
			ok = false
		}
		return ok
	})
	if !ok || self == nil || other == nil || self.Pos() > other.Pos() { // Go evaluates the receiver first
		return nil
	}
	return &opTemplate{x: x, arith: arith || !legacy, bool: untypedBool(x)}
}

func untypedBool(x ast.Expr) bool {
	switch x := x.(type) {
	case *ast.ParenExpr:
		return untypedBool(x.X)
	case *ast.UnaryExpr:
		return x.Op == token.NOT
	case *ast.BinaryExpr:
		return x.Op.Precedence() <= token.EQL.Precedence() // ||, && and the comparisons
	}
	return false
}

// with is the body with self and other replaced: positions dropped, so it prints on one line.
func (t *opTemplate) with(self, other ast.Expr) ast.Expr {
	var sub func(ast.Expr) ast.Expr
	sub = func(x ast.Expr) ast.Expr {
		switch x := x.(type) {
		case *ast.Ident:
			switch x.Name {
			case "self":
				return self
			case "other":
				return other
			}
			return &ast.Ident{Name: x.Name}
		case *ast.BasicLit:
			return &ast.BasicLit{Kind: x.Kind, Value: x.Value}
		case *ast.BinaryExpr:
			return &ast.BinaryExpr{X: sub(x.X), Op: x.Op, Y: sub(x.Y)}
		case *ast.UnaryExpr:
			return &ast.UnaryExpr{Op: x.Op, X: sub(x.X)}
		case *ast.ParenExpr:
			return &ast.ParenExpr{X: sub(x.X)}
		case *ast.CallExpr:
			args := make([]ast.Expr, len(x.Args))
			for i, a := range x.Args {
				args[i] = sub(a)
			}
			return &ast.CallExpr{Fun: sub(x.Fun), Args: args}
		}
		panic("rugaroo: opTemplate node parseOpTemplate let through")
	}
	return sub(t.x)
}

// inlineOperator: Go inlines `Float.Op_mul(a, b)` too, but leaves a NOP inline mark per call, a third of mandelbrot's inner loop (decision 401).
func inlineOperator(m *Method, recv expr, args []string) (string, bool) {
	if m.Kind != kindPrimitive || len(args) != 1 || len(m.Params) != 1 || m.Params[0].Name != "other" || classOf(recv.typ) != m.Owner || classOf(m.Params[0].Type) != m.Owner {
		return "", false
	}
	body := strings.TrimSpace(m.Node.Body.(*parser.StatementsNode).Body[0].(*parser.XStringNode).Unescaped.Value)
	t := opTemplateOf(body)
	if t == nil || t.bool && !isClass(m.Ret, "Boolean") || t.arith && goConstExpr(recv.code) && goConstExpr(args[0]) { // `0.1 + 0.2` would fold exactly to 0.3
		return "", false
	}
	if recv.code == args[0] && !strings.Contains(body, "*") && !strings.Contains(body, "+") { // gocritic's dupSubExpr rejects `x == x` (NaN's test) and `x - x`
		return "", false
	}
	x := t.with(&ast.Ident{Name: goOperand(recv.code)}, &ast.Ident{Name: goOperand(args[0])}) // operands stay text until expressions are AST
	if t.bool {
		x = &ast.CallExpr{Fun: &ast.Ident{Name: "Boolean"}, Args: []ast.Expr{x}}
	} else if _, bare := x.(*ast.BinaryExpr); bare { // callers may append `.M()` to it
		x = &ast.ParenExpr{X: x}
	}
	var b strings.Builder
	_ = printer.Fprint(&b, token.NewFileSet(), x) // a strings.Builder does not fail
	return b.String(), true
}
