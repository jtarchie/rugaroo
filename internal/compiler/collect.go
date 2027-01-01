package compiler

import (
	"context"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// noteProcBlocks: a gem's proc or lambda literal takes `&blk` (decision 609), whose own type rbDyn_procCall's table needs.
func (c *Compiler) noteProcBlocks(found bool) {
	if found {
		c.procBlocks = true
		c.goType(TFunc{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}, Proc: true})
	}
}

// collectTopCond takes a top-level condition: one known at compile time keeps one branch, put ahead of the queue
// (decision 167), one that assigns constants places them (condConsts), any other is a statement of main.
func (c *Compiler) collectTopCond(ctx context.Context, f *File, n parser.Node, queue []parser.Node) []parser.Node {
	if _, isCase := n.(*parser.CaseNode); !isCase {
		if branch, ok := c.topBranch(f, n); ok {
			return append(slices.Clip(branch), queue...)
		}
	}
	if m, ok := c.condConsts(f, n, nil); ok {
		return c.placeTopCondConsts(ctx, f, m, queue)
	}
	c.scanAnon(ctx, f, n, nil)
	c.addMainStmt(f, n)
	return queue
}

// collect declares the classes, modules, methods and constants of f's top-level statements (the first pass over a file).
func (c *Compiler) collect(ctx context.Context, f *File) {
	if c.gemFile(f) {
		c.noteProcBlocks(lenientBlockParams(f))
	}
	queue := f.Root.Statements.Body
	locals := map[string]bool{} // the top level's, so far
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		switch w := n.(type) {
		case *parser.LocalVariableWriteNode:
			locals[w.Name] = true
		case *parser.ConstantOrWriteNode:
			if n = c.constOrWrite(f, w, nil); n == nil {
				continue
			}
		}
		c.keepGoing(func() {
			if copies, ok := c.topSpecLoop(ctx, f, n); ok {
				queue = append(copies, queue...)
				return
			}
			switch n := n.(type) {
			case *parser.IfNode, *parser.UnlessNode, *parser.CaseNode:
				queue = c.collectTopCond(ctx, f, n, queue)
			case *parser.ClassNode:
				c.collectClass(ctx, f, n, nil)
			case *parser.ModuleNode:
				c.collectModule(ctx, f, n, nil)
			case *parser.SingletonClassNode: // `class << Diff::LCS` outside its module (diff-lcs)
				if target, _ := c.lookupConst(f, n.Expression, nil); target == nil {
					c.addMainStmt(f, n)
					return
				}
				c.scanAnon(ctx, f, n.Body, nil)
				c.collectSingletonClass(ctx, f, nil, n, nil)
			case *parser.DefNode:
				c.collectTopDef(f, n)
				c.scanDefBody(ctx, f, n.Body, nil)
			case *parser.ConstantWriteNode:
				if call, kind := c.valueClassAt(f, n.Value, nil); call != nil {
					c.collectValueClass(ctx, f, n, call, kind, nil)
					return
				}
				if call, isModule := anonClassCall(n.Value); call != nil && !f.isPrelude() {
					c.collectNamedAnon(ctx, f, n, call, isModule, nil)
					return
				}
				c.scanAnon(ctx, f, n.Value, nil)
				c.addConst(f, n, n.Name, nil)
				if readsLocal(n.Value, locals) { // `dir = __dir__ || raise; LIB = Pathname(dir)`: runs where it stands, with them
					c.consts[n.Name].inMain = true
					c.addMainStmt(f, n)
				}
			case *parser.ConstantPathWriteNode: // `Rack::X = v` at the top level
				if mf, v := c.collectMacroConst(ctx, f, n.Value, nil); mf != f {
					c.addConstAt(mf, v, c.declName(f, n.Target, nil), v, nil)
					return
				}
				if parent, _ := c.lookupConst(f, n.Target.Parent, nil); parent != nil && n.Target.Name != nil && !f.isPrelude() { // `MIME::Types::Cache = Struct.new(:version, :data)`: as inside the module
					if call, kind := c.valueClassAt(f, n.Value, nil); call != nil {
						c.collectValueClass(ctx, f, &parser.ConstantWriteNode{Location: n.Location, Name: *n.Target.Name, NameLoc: n.Target.NameLoc, Value: n.Value, OperatorLoc: n.OperatorLoc}, call, kind, []*Class{parent})
						return
					}
				}
				c.scanAnon(ctx, f, n.Value, nil)
				c.addConstAt(f, n, c.declName(f, n.Target, nil), n.Value, nil)
			case *parser.PreExecutionNode: // BEGIN runs before the rest of its file, in the top-level scope
				c.addBegin(f, n)
			case *parser.XStringNode:
				if !f.isPrelude() {
					c.errorf(f, n, "top-level %%x{} is only allowed in the prelude")
				}
				c.verbatim = append(c.verbatim, verbatim{srcPos: srcPos{f, f.line(n.Location.StartOffset)}, code: n.Unescaped.Value})
			case *parser.CallNode:
				c.collectTopCall(ctx, f, n)
			case *parser.BeginNode:
				c.addMainStmt(f, c.beginRequires(ctx, f, n))
			default:
				c.scanAnon(ctx, f, n, nil)
				c.addMainStmt(f, n)
			}
		})
	}
}

// addBegin records what a file's `BEGIN { }` runs.
func (c *Compiler) addBegin(f *File, n *parser.PreExecutionNode) {
	if c.beginStmts == nil {
		c.beginStmts = map[*File][]parser.Node{}
	}
	if n.Statements != nil {
		c.beginStmts[f] = append(c.beginStmts[f], n.Statements.Body...)
	}
}
