package compiler

import (
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// sub!, gsub!, tr! and tr_s! answer nil when nothing matched, not when nothing changed: `"abc".sub!(/b/, "b")` is the
// String (decision 172). An edit's result that differs matched; for one that does not the match is asked again, but
// where the literals say that a match would have changed it.

// bangAsks is the runtime's test of an edit that left the String as it was, "" for one that then did not match.
func (f *fctx) bangAsks(n *parser.CallNode, args []parser.Node) string {
	if len(args) == 0 || slices.ContainsFunc(args, isSplat) || f.unread == parser.Node(n) {
		return ""
	}
	switch n.Name {
	case "tr!", "tr_s!":
		if len(args) == 2 && !trKeeps(args[0], args[1]) {
			return ""
		}
		return "Tred"
	case "sub!", "gsub!":
		if len(args) == 1 && n.Block == nil || len(args) == 2 && !subKeeps(args[0], args[1], n.Name == "gsub!") {
			return ""
		}
		return "Subbed"
	}
	return ""
}

// bangArgs is n with the argument a second match reads evaluated once.
func (f *fctx) bangArgs(n *parser.CallNode) *parser.CallNode {
	args := callArgs(n)
	if f.bangAsks(n, args) == "" || pureNode(args[0]) {
		return n
	}
	c, in := *n, *n.Arguments
	in.Arguments = f.pinArgs(args, 1)
	c.Arguments = &in
	if f.unread == parser.Node(n) {
		f.unread = &c
	}
	return &c
}

// trKeeps: `s.tr(from, to)` may put a character in its own place.
func trKeeps(from, to parser.Node) bool {
	a, ok1 := from.(*parser.StringNode)
	b, ok2 := to.(*parser.StringNode)
	if !ok1 || !ok2 {
		return true
	}
	x, y := a.Unescaped.Value, b.Unescaped.Value
	return y != "" && (strings.ContainsAny(x+y, "^-\\") || strings.ContainsAny(x, y))
}

// subKeeps: a match of from may be its own replacement to.
func subKeeps(from, to parser.Node, all bool) bool {
	r, ok := to.(*parser.StringNode)
	if !ok || strings.Contains(r.Unescaped.Value, `\`) || strings.ContainsFunc(r.Unescaped.Value, func(c rune) bool { return c < ' ' || c > '~' }) {
		return true
	}
	with := r.Unescaped.Value
	switch p := from.(type) {
	case *parser.StringNode:
		return p.Unescaped.Value == with
	case *parser.RegularExpressionNode:
		if p.IsEXTENDED() || p.IsIGNORE_CASE() {
			return true
		}
		re, err := syntax.Parse(p.Unescaped.Value, syntax.Perl|syntax.DotNL)
		if err != nil { // a lookaround, \h
			return true
		}
		re = re.Simplify()
		if min := reMinLen(re); min > len(with) || all && min < len(with) { // gsub: a shorter match and a longer one may make up for each other
			return min <= len(with)
		}
		return reMayMatch(re, with)
	}
	return true
}

// reMinLen is the fewest characters re matches.
func reMinLen(re *syntax.Regexp) int {
	switch re.Op { //nolint:exhaustive // the others may match nothing
	case syntax.OpLiteral:
		return len(re.Rune)
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return 1
	case syntax.OpCapture, syntax.OpPlus:
		return reMinLen(re.Sub[0])
	case syntax.OpRepeat:
		return re.Min * reMinLen(re.Sub[0])
	case syntax.OpConcat:
		n := 0
		for _, s := range re.Sub {
			n += reMinLen(s)
		}
		return n
	case syntax.OpAlternate:
		n := reMinLen(re.Sub[0])
		for _, s := range re.Sub[1:] {
			n = min(n, reMinLen(s))
		}
		return n
	}
	return 0
}

// reMayMatch: re, whatever is around the match, may match all of s.
func reMayMatch(re *syntax.Regexp, s string) bool {
	loosen(re)
	whole, err := regexp.Compile(`\A(?:` + re.String() + `)\z`)
	return err != nil || whole.MatchString(s)
}

// loosen takes re's assertions away: what is around a match decides them.
func loosen(re *syntax.Regexp) {
	if re.Op >= syntax.OpBeginLine && re.Op <= syntax.OpNoWordBoundary {
		re.Op = syntax.OpEmptyMatch
	}
	for _, sub := range re.Sub {
		loosen(sub)
	}
}
