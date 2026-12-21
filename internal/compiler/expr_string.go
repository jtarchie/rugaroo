package compiler

import (
	"fmt"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// genMatchWrite is `/(?<year>\d+)/ =~ s`: =~ through Regexp#match, then
// each named group into the local of its name (nil when nothing matched).
func (f *fctx) genMatchWrite(n *parser.MatchWriteNode) expr {
	call := n.Call
	re := f.genExpr(call.Receiver, nil)
	m := f.genMethodCall(call, re, "match", callArgs(call), nil)
	tmp := f.newTmp()
	if f.lastMatch != "" { // a frame that reads $~ (Regexp.last_match(:name)) sees this match too (decision 171)
		f.define(tmp, leaf(fmt.Sprintf("rbMatchKeep(&%s, %s)", f.lastMatch, goRender(f.materialize(m)))))
	} else {
		f.define(tmp, goIdentOr(goRender(f.materialize(m))))
	}
	for _, t := range n.Targets {
		lt, ok := t.(*parser.LocalVariableTargetNode)
		if !ok {
			f.errorf(t, "unsupported named capture target %s", nodeType(t))
		}
		f.assignLocal(lt, lt.Name, expr{x: goCall("rbMatchCapture", "", goExpr(tmp), strLit(lt.Name)), typ: TOpt{Elem: f.cls("String")}}, nil)
	}
	return expr{x: goCall("rbOptFromPtr", "", goCall("rbMatchPos", "", goExpr(tmp))), typ: TOpt{Elem: f.cls("Integer")}}
}
