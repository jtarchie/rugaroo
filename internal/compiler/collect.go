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
		if w, ok := n.(*parser.LocalVariableWriteNode); ok {
			locals[w.Name] = true
		}
		if w, ok := n.(*parser.ConstantOrWriteNode); ok && !f.isPrelude() {
			if n = c.constOrWrite(f, w, nil); n == nil {
				continue
			}
		}
		c.keepGoing(func() {
			switch n := n.(type) {
			case *parser.IfNode, *parser.UnlessNode: // a condition known at compile time keeps one branch (decision 167)
				if branch, ok := c.topBranch(f, n); ok {
					queue = append(slices.Clip(branch), queue...)
					return
				}
				if m, ok := c.condConsts(f, n, nil); ok {
					queue = c.placeTopCondConsts(ctx, f, m, queue)
					return
				}
				c.scanAnon(ctx, f, n, nil)
				c.addMainStmt(f, n)
			case *parser.CaseNode:
				if m, ok := c.condConsts(f, n, nil); ok {
					queue = c.placeTopCondConsts(ctx, f, m, queue)
					return
				}
				c.scanAnon(ctx, f, n, nil)
				c.addMainStmt(f, n)
			case *parser.ClassNode:
				c.collectClass(ctx, f, n, nil)
			case *parser.ModuleNode:
				c.collectModule(ctx, f, n, nil)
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
				c.scanAnon(ctx, f, n.Value, nil)
				c.addConstAt(f, n, c.declName(f, n.Target, nil), n.Value, nil)
			case *parser.PreExecutionNode: // BEGIN runs before the rest of its file, in the top-level scope
				if c.beginStmts == nil {
					c.beginStmts = map[*File][]parser.Node{}
				}
				if n.Statements != nil {
					c.beginStmts[f] = append(c.beginStmts[f], n.Statements.Body...)
				}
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
