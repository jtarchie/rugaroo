package compiler

import (
	"go/ast"
	"go/printer"
	"go/token"
	"strings"
	"testing"
)

func TestOpTemplate(t *testing.T) {
	t.Parallel()
	for body, ok := range map[string]bool{
		"self & other":                      true,
		"self != other":                     true,
		"self || other":                     false,
		"Float(float64(self * other))":      true, // legacy: float64 trusted
		"Integer(float64(self * other))":    false,
		"rbIntShl(self, other)":             false, // a Ruby local named rbIntShl would shadow it
		"Integer(cmp.Compare(self, other))": false,
		"other - self":                      false, // the argument would run before the receiver
		"self + self + other":               false,
		"func() Integer { return self }()":  false,
	} {
		if got := opTemplateOf(body) != nil; got != ok {
			t.Errorf("%q: inlinable %v, want %v", body, got, ok)
		}
	}
	x := opTemplateOf("self & other").with(&ast.Ident{Name: "a.f"}, &ast.Ident{Name: "(b | c)"})
	var b strings.Builder
	_ = printer.Fprint(&b, token.NewFileSet(), x)
	if b.String() != "a.f & (b | c)" {
		t.Errorf("with: %q", b.String())
	}
	if !opTemplateOf("self != other").bool || opTemplateOf("self & other").bool {
		t.Error("untyped bool")
	}
}
