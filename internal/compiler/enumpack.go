package compiler

import (
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// An Enumerable whose each yields several values (`yield key, value`) has one element per yield, the values together:
// MRI packs them for to_a, first, select and the rest. Its each hands its block one tuple, so Enumerable's element is a
// type of its own (decision 637), and a block's `|k, v|` takes it apart. A block with one parameter reads the whole tuple
// except where MRI passes the values on as they come (multiYieldNames, each itself): there `|k|` is the first.

// severalYields reports each as an unannotated def whose every yield passes the same number of values, two to four.
func severalYields(each *Method) bool {
	if each == nil || each.Node == nil || each.sig != nil || each.sigText != "" || each.Node.Body == nil {
		return false
	}
	n := 0
	same := true
	walkNode(each.Node.Body, func(x parser.Node) (hit, descend bool) {
		if y, ok := x.(*parser.YieldNode); ok {
			args := argList(y.Arguments)
			if n != 0 && len(args) != n || slices.ContainsFunc(args, func(a parser.Node) bool {
				_, kw := a.(*parser.KeywordHashNode)
				return kw || isSplat(a)
			}) {
				same = false
			}
			n = len(args)
		}
		return false, !opensScope(x)
	})
	return same && n >= 2 && n <= 4
}

// packedYield is `yield a, b` as `yield [a, b]`, the same node each time.
func (c *Compiler) packedYield(n *parser.YieldNode) *parser.YieldNode {
	if args := argList(n.Arguments); len(args) == 1 {
		return n
	}
	if c.packed == nil {
		c.packed = map[*parser.YieldNode]*parser.YieldNode{}
	}
	if c.packed[n] == nil {
		loc := n.Arguments.Location
		y := *n
		y.Arguments = &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{&parser.ArrayNode{Location: loc, Elements: n.Arguments.Arguments}}}
		c.packed[n] = &y
	}
	return c.packed[n]
}

// yieldsValues reports a receiver whose each yields several values: a class whose own each does, or the Enumerator of a
// block that says `y.yield a, b`. ponytail: an Enumerator that passed through a parameter or an ivar is not known as one.
func yieldsValues(t Type) bool {
	tc, ok := stripOpt(t).(TClass)
	if !ok {
		return false
	}
	if len(tc.Args) == 1 && (tc.C.RubyName == "Enumerator" || tc.C.RubyName == "Enumerator::Lazy") {
		tt, ok := tc.Args[0].(TTuple)
		return ok && tt.Vals
	}
	e := tc.C.lookup("each")
	return e != nil && e.M.packsYield
}

// spreadBlock is the block a call of name on recv hands over: for a method that passes on the values recv's each
// yields as MRI does, a lone `|x|` takes the first of them (pairBlock on a copy, the same one each time).
func (c *Compiler) spreadBlock(recv Type, name string, args []parser.Node, block parser.Node) parser.Node {
	if !c.packsYields && len(c.yieldedValues) == 0 || block == nil || len(args) > 0 || !multiYieldNames[name] && name != "each" || !yieldsValues(recv) {
		return block
	}
	if was, ok := c.spreadBlocks[block]; ok {
		return was
	}
	call := &parser.CallNode{Block: block}
	if b, ok := block.(*parser.BlockNode); ok {
		b2 := *b
		if ps, ok := b.Parameters.(*parser.BlockParametersNode); ok && ps.Parameters != nil {
			ps2, in := *ps, *ps.Parameters
			ps2.Parameters = &in
			b2.Parameters = &ps2
		}
		if st, ok := b.Body.(*parser.StatementsNode); ok {
			st2 := *st
			b2.Body = &st2
		}
		call.Block = &b2
	}
	pairBlock(call)
	if c.spreadBlocks == nil {
		c.spreadBlocks = map[parser.Node]parser.Node{}
	}
	c.spreadBlocks[block], c.spreadBlocks[call.Block] = call.Block, call.Block
	return call.Block
}

// spreadIter is n with spreadBlock's block.
func (c *Compiler) spreadIter(recv Type, n *parser.CallNode) *parser.CallNode {
	block := c.spreadBlock(recv, n.Name, callArgs(n), n.Block)
	if block == n.Block {
		return n
	}
	call := *n
	call.Block = block
	return &call
}

// yieldRecv is a receiver's type, the enclosing class for self's variable.
func (f *fctx) yieldRecv(t Type) Type {
	if tv, ok := t.(TVar); ok && tv.Name == "Self" && f.owner != nil {
		return TClass{C: f.owner}
	}
	return t
}
