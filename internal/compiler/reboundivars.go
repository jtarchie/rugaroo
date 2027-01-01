package compiler

import (
	"go/ast"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// declareReboundIvars finds the blocks a gem's class body gives to a class method that takes any block (rouge's
// `start do @css = CSS.new end`, `state :root do rule(/x/) { @depth += 1 } end`): such a block is kept and later run on
// an instance, or on the class if the method just calls it. Its ivars are self's, whichever that is, so they are read
// and written by name, and each one the block writes is a field, untyped, of both (decision 665).
func (c *Compiler) declareReboundIvars() {
	c.reboundBlocks = map[parser.Node]bool{}
	for _, cs := range c.classStmts {
		if !c.gemFile(cs.file) || len(cs.scope) == 0 {
			continue
		}
		cls := cs.scope[len(cs.scope)-1]
		if cls.IsModule || cls.meta == nil || !cls.isStruct() {
			continue
		}
		stmts := []parser.Node{cs.Node}
		if st, ok := cs.Node.(*parser.StatementsNode); ok {
			stmts = st.Body
		}
		for _, s := range stmts {
			call, ok := s.(*parser.CallNode)
			if !ok || call.Receiver != nil {
				continue
			}
			blk, ok := call.Block.(*parser.BlockNode)
			if !ok {
				continue
			}
			e := cls.meta.lookup(call.Name)
			if e == nil || e.M.Node == nil || e.M.File == nil || !c.gemFile(e.M.File) || e.M.Block == nil || e.M.Block.Self != nil || !anyRestBlock(e.M.Block) {
				continue
			}
			c.declareBlockIvars(cs.file, cls, blk)
		}
	}
}

// declareBlockIvars marks blk, when it uses an ivar, and declares those it writes on cls and its class object.
func (c *Compiler) declareBlockIvars(f *File, cls *Class, blk *parser.BlockNode) {
	line := f.line(blk.Location.StartOffset)
	anyNode(blk, func(n parser.Node) bool {
		name, write := ivarUse(n)
		if name == "" {
			return false
		}
		c.reboundBlocks[blk] = true
		if !write {
			return false
		}
		for _, k := range []*Class{c.ivarTop(cls, name), c.ivarTop(cls.meta, name)} {
			if iv := c.findIvar(k, name); iv == nil {
				c.declareIvar(k, name, TAny{}, f, line)
			}
		}
		return false
	})
}

// ivarTop is the topmost gem class of cls's chain whose methods name the ivar, which holds the field for those below it.
func (c *Compiler) ivarTop(cls *Class, name string) *Class {
	top := cls
	for k := cls.Super; k != nil; k = k.Super {
		for _, m := range k.MethodList {
			if m.Node != nil && m.File != nil && c.gemFile(m.File) && anyNode(m.Node.Body, func(n parser.Node) bool { x, _ := ivarUse(n); return x == name }) {
				top = k
				break
			}
		}
	}
	return top
}

// reboundSelf reports gem code whose self is whichever object runs it: such a class-body block, or a block given to an
// untyped object's instance_eval (http-cookie's `other.instance_eval { @store.dup }`).
func (f *fctx) reboundSelf() bool {
	return f.owner != nil && f.selfCode != "" && isAny(f.selfType) && f.lenient()
}

// genReboundIvar is an ivar's read or write in such a block.
func (f *fctx) genReboundIvar(n parser.Node) (expr, bool) {
	if !f.reboundSelf() {
		return expr{}, false
	}
	read := func(name string, loc parser.Location) parser.Node {
		return &parser.InstanceVariableReadNode{Name: name, Location: loc}
	}
	write := func(name string, loc parser.Location, v parser.Node) parser.Node {
		return &parser.InstanceVariableWriteNode{Name: name, NameLoc: loc, Value: v, Location: n.GetLocation()}
	}
	switch n := n.(type) {
	case *parser.InstanceVariableReadNode:
		return expr{x: f.ivarByName("rbIvarGet", n.Name), typ: TAny{}}, true
	case *parser.InstanceVariableWriteNode:
		return f.genIncluderIvarWrite(n), true
	case *parser.InstanceVariableOrWriteNode:
		return f.genExpr(&parser.OrNode{Left: read(n.Name, n.NameLoc), Right: write(n.Name, n.NameLoc, n.Value), Location: n.Location}, nil), true
	case *parser.InstanceVariableOperatorWriteNode:
		cur := f.holdLeft(n, read(n.Name, n.NameLoc), expr{x: f.ivarByName("rbIvarGet", n.Name), typ: TAny{}}, n.Value)
		v := f.genOp(n, cur, n.BinaryOperator, n.Value)
		return f.genIncluderIvarWrite(write(n.Name, n.NameLoc, &exprNode{e: v}).(*parser.InstanceVariableWriteNode)), true
	}
	return expr{}, false
}

func (f *fctx) ivarByName(fn, name string, v ...ast.Expr) ast.Expr {
	return goCall(fn, "", append([]ast.Expr{goExpr(f.selfCode), goCall("Symbol", "", strLit(name))}, v...)...)
}
