package compiler

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// unionCheckComment is a source's `# union_check: mode` line (decision 542).
var unionCheckComment = regexp.MustCompile(`(?m)^# union_check: (\S+)\s*$`)

// unionRuntime: a union member a call cannot take raises at run time instead of decision 150's error (file's line, else the flag; decision 542).
func (f *fctx) unionRuntime() bool {
	if f.f != nil && f.f.isPrelude() {
		return false
	}
	if f.f != nil && f.f.unionCheck != "" {
		return f.f.unionCheck == "runtime"
	}
	return f.c.env.UnionCheck == "runtime"
}

// unionRaise is the Go statement a member's arm runs instead of failing to compile, given the members whose arms compiled; "" keeps the error.
type unionRaise func(m Type, sw string, took []Type) string

// unionRecvRaise is a receiver member without the method under --union-check=runtime: MRI's NoMethodError; "" keeps any other arm error.
func (f *fctx) unionRecvRaise(name string) unionRaise {
	if !f.unionRuntime() {
		return nil
	}
	return func(m Type, sw string, _ []Type) string {
		if mc, ok := m.(TClass); ok && f.resolve(mc, name) == nil {
			return fmt.Sprintf("panic(rbNoMethod(%q, %s, false))", name, sw)
		}
		return ""
	}
}

// unionArgRaise is an argument member the call cannot take under --union-check=runtime: the error MRI's core operator raises, else TypeError at the boundary.
func (f *fctx) unionArgRaise(recv expr, name string) unionRaise {
	if !f.unionRuntime() {
		return nil
	}
	rc, _ := recv.typ.(TClass)
	core := false // only the prelude's operators raise MRI's C-level errors; a program's own `<` gets the boundary TypeError
	if rc.C != nil {
		e := f.resolve(rc, name)
		core = e != nil && e.M != nil && e.M.File != nil && e.M.File.isPrelude()
	}
	return func(_ Type, sw string, took []Type) string {
		switch {
		case core && slices.Contains(nilCompareOps, name):
			return fmt.Sprintf("panic(rbCmpErrOf(%q, %s))", rc.C.RubyName, sw)
		case core && (rc.C.RubyName == "Integer" || rc.C.RubyName == "Float") && slices.Contains(nilCoerceOps, name):
			return fmt.Sprintf("panic(rbCoerceErr(%s, %q))", sw, rc.C.RubyName)
		}
		var want []string
		for _, m := range took {
			if mc, ok := m.(TClass); ok {
				want = append(want, mc.C.RubyName)
			} else {
				want = append(want, m.String())
			}
		}
		return fmt.Sprintf("panic(rbConvError(%s, %q))", sw, strings.Join(want, " | "))
	}
}

// unionRaises fills bad with each failed arm's raise: a gem's TypeError (decision 172), or under --union-check=runtime the site's own error when another member's arm compiled; else the arm's compile error.
func (f *fctx) unionRaises(n parser.Node, u TUnion, sw string, failed map[int]string, took []Type, raise unionRaise, bad map[int]string) {
	for i, m := range u.Members {
		msg, ok := failed[i]
		switch {
		case !ok:
		case f.lenient():
			bad[i] = fmt.Sprintf("panic(NewTypeError(Ref(String(%q))))", "rugaroo: "+msg)
		default:
			if bad[i] = raise(m, sw, took); bad[i] == "" || len(took) == 0 {
				f.errorf(n, "%s", msg)
			}
			f.warn(n, "%s: raises at run time (--union-check=runtime)", msg)
		}
	}
}
