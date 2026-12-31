package compiler

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A describe's block is ordinary code in MRI: it runs once, its locals are shared by every hook and example written
// inside it, and a loop in it defines examples (#162). Here it is a class body (decision 83), so before it is collected:
// a local of the block becomes an attribute of a hidden module, one variable as in MRI, and a loop over elements known
// at compile time becomes one copy of its body per element. Both work on copies: the file's tree is parsed once and
// shared by every pass (decision 479).

// specVars is the prefix of the hidden module holding one block's locals, as attributes `v_name`.
const specVars = "RbSpecVars"

// specLoopMax is the most examples one loop is unrolled to.
const specLoopMax = 1000

// specBody is a describe's body as statements a class body takes, and those that run where the file loads.
func (c *Compiler) specBody(ctx context.Context, f *File, blk *parser.BlockNode) (body parser.Node, load []parser.Node) {
	stmts := stmtsOf(blk.Body)
	if len(blk.Locals) == 0 && !slices.ContainsFunc(stmts, func(s parser.Node) bool { return isSpecLoop(s) || specLoadTime(s) }) {
		return blk.Body, nil
	}
	lits := specLiterals(f, stmts)
	var mod string
	if len(blk.Locals) > 0 {
		var use func(parser.Node) parser.Node
		mod, use = c.specHolder()
		stmts = stmtsOf(rewriteLocals(blk.Body, 0, use))
		var inits []parser.Node
		inits, stmts = c.firstWrites(mod, stmts)
		c.declareHolder(ctx, f, blk.Location, mod, blk.Locals, inits)
	}
	out := &parser.StatementsNode{Location: blk.Location}
	for _, s := range stmts {
		if !isSpecLoop(s) {
			if specLoadTime(s) {
				if c.specAt >= 0 {
					c.errorf(f, s, "a statement on a describe's local, in a describe a loop defines, is not supported unless it first assigns a literal")
				}
				load = append(load, s)
			} else {
				out.Body = append(out.Body, s)
			}
			continue
		}
		for _, s := range c.unrollSpecLoops(ctx, f, []parser.Node{s}, lits) {
			if specLoadTime(s) { // where the loop is, in the order its copies run
				load = append(load, &parser.StatementsNode{Location: parser.Location{StartOffset: c.loopAt(s)}, Body: []parser.Node{s}})
			} else {
				out.Body = append(out.Body, s)
			}
		}
	}
	return out, load
}

// specHolder names the hidden module of a block's locals and answers what each use of one becomes; declareHolder makes it.
func (c *Compiler) specHolder() (mod string, use func(parser.Node) parser.Node) {
	c.specHolders++
	mod = specVars + strconv.Itoa(c.specHolders)
	recv := func(at parser.Location) parser.Node { return &parser.ConstantReadNode{Location: at, Name: mod} }
	return mod, func(n parser.Node) parser.Node {
		at := n.GetLocation()
		switch n := n.(type) {
		case *parser.LocalVariableReadNode:
			return &parser.CallNode{Location: at, Receiver: recv(at), Name: "v_" + n.Name}
		case *parser.LocalVariableWriteNode:
			return &parser.CallNode{Location: at, Receiver: recv(n.NameLoc), Name: "v_" + n.Name + "=", Arguments: &parser.ArgumentsNode{Location: n.Value.GetLocation(), Arguments: []parser.Node{n.Value}}}
		case *parser.LocalVariableTargetNode:
			return &parser.CallTargetNode{Location: at, Receiver: recv(at), Name: "v_" + n.Name + "=", MessageLoc: at}
		case *parser.LocalVariableOperatorWriteNode:
			return &parser.CallOperatorWriteNode{Location: at, Receiver: recv(n.NameLoc), ReadName: "v_" + n.Name, WriteName: "v_" + n.Name + "=", BinaryOperator: n.BinaryOperator, BinaryOperatorLoc: n.BinaryOperatorLoc, Value: n.Value}
		case *parser.LocalVariableOrWriteNode:
			return &parser.CallOrWriteNode{Location: at, Receiver: recv(n.NameLoc), ReadName: "v_" + n.Name, WriteName: "v_" + n.Name + "=", OperatorLoc: n.OperatorLoc, Value: n.Value}
		case *parser.LocalVariableAndWriteNode:
			return &parser.CallAndWriteNode{Location: at, Receiver: recv(n.NameLoc), ReadName: "v_" + n.Name, WriteName: "v_" + n.Name + "=", OperatorLoc: n.OperatorLoc, Value: n.Value}
		}
		return n
	}
}

// declareHolder declares the hidden module mod of the locals names, whose body runs inits.
func (c *Compiler) declareHolder(ctx context.Context, f *File, loc parser.Location, mod string, names []string, inits []parser.Node) {
	attrs := &parser.ArgumentsNode{Location: loc}
	for _, n := range names {
		attrs.Arguments = append(attrs.Arguments, &parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: "v_" + n}})
	}
	accessors := &parser.SingletonClassNode{Location: loc, Expression: &parser.SelfNode{Location: loc}, Body: &parser.StatementsNode{Location: loc,
		Body: []parser.Node{&parser.CallNode{Location: loc, Name: "attr_accessor", Arguments: attrs}}}}
	c.collectModule(ctx, f, &parser.ModuleNode{Location: loc, ConstantPath: &parser.ConstantReadNode{Location: loc, Name: mod}, Name: mod,
		Body: &parser.StatementsNode{Location: loc, Body: append([]parser.Node{accessors}, inits...)}}, nil)
}

// firstWrites takes the first `x = v` of each local of mod out of stmts, as `@v_x = v` for the module's body: what is
// assigned there is never nil after. In a loop's copy (c.specAt) only a literal's, which can run ahead of the others.
func (c *Compiler) firstWrites(mod string, stmts []parser.Node) (inits, rest []parser.Node) {
	seen := map[string]bool{}
	for _, s := range stmts {
		var used []string
		anyNode(s, func(n parser.Node) bool {
			if v := specVar(n); v != "" {
				used = append(used, v)
			}
			return false
		})
		w, ok := s.(*parser.CallNode)
		v := specVar(s)
		if k, isRead := specRecv(w, ok); isRead && k == mod && strings.HasSuffix(w.Name, "=") && !seen[v] && (c.specAt < 0 || pureLiteral(callArgs(w)[0])) {
			loc := w.Location
			if c.specAt >= 0 {
				loc = parser.Location{StartOffset: c.specAt}
			}
			inits = append(inits, &parser.InstanceVariableWriteNode{Location: loc, NameLoc: w.Receiver.GetLocation(), Name: "@v_" + v, Value: callArgs(w)[0]})
		} else {
			rest = append(rest, s)
		}
		for _, u := range used {
			seen[u] = true
		}
	}
	return inits, rest
}

// specRecv is the hidden module a call is on.
func specRecv(n *parser.CallNode, ok bool) (string, bool) {
	if !ok || n == nil {
		return "", false
	}
	k, ok := n.Receiver.(*parser.ConstantReadNode)
	if !ok || !strings.HasPrefix(k.Name, specVars) {
		return "", false
	}
	return k.Name, true
}

// pureLiteral: a literal, an Array or Hash of them, or a call on one with such arguments (`"a".size`, `2 * 3`): it reads
// and changes nothing else, so when it runs does not matter.
func pureLiteral(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.ArrayNode:
		return !slices.ContainsFunc(n.Elements, func(e parser.Node) bool { return !pureLiteral(e) })
	case *parser.HashNode:
		return !slices.ContainsFunc(n.Elements, func(e parser.Node) bool {
			a, ok := e.(*parser.AssocNode)
			return !ok || !pureLiteral(a.Key) || !pureLiteral(a.Value)
		})
	case *parser.CallNode:
		return n.Receiver != nil && n.Block == nil && pureLiteral(n.Receiver) && !slices.ContainsFunc(callArgs(n), func(a parser.Node) bool { return !pureLiteral(a) })
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		return false
	}
	return inPlace(n)
}

// specVar is the name of the shared local n reads or writes, "" for any other node.
func specVar(n parser.Node) string {
	of := func(recv parser.Node, name string) string {
		if k, ok := recv.(*parser.ConstantReadNode); ok && strings.HasPrefix(k.Name, specVars) {
			return strings.TrimSuffix(strings.TrimPrefix(name, "v_"), "=")
		}
		return ""
	}
	switch n := n.(type) {
	case *parser.CallNode:
		return of(n.Receiver, n.Name)
	case *parser.CallTargetNode:
		return of(n.Receiver, n.Name)
	case *parser.CallOperatorWriteNode:
		return of(n.Receiver, n.WriteName)
	case *parser.CallOrWriteNode:
		return of(n.Receiver, n.WriteName)
	case *parser.CallAndWriteNode:
		return of(n.Receiver, n.WriteName)
	}
	return ""
}

// specLoadTime: a statement on a shared local (`a = 1`, `a << 2`, `a, b = 1, 2`), which runs where the describe is.
func specLoadTime(n parser.Node) bool {
	if specVar(n) != "" {
		return true
	}
	switch n := n.(type) {
	case *parser.CallNode:
		return n.Receiver != nil && specLoadTime(n.Receiver)
	case *parser.MultiWriteNode:
		return slices.ContainsFunc(n.Lefts, func(t parser.Node) bool { return specVar(t) != "" })
	}
	return false
}

// specLocal is a local variable node's name and how many scopes out its local is.
func specLocal(n parser.Node) (string, uint32, bool) {
	switch n := n.(type) {
	case *parser.LocalVariableReadNode:
		return n.Name, n.Depth, true
	case *parser.LocalVariableWriteNode:
		return n.Name, n.Depth, true
	case *parser.LocalVariableTargetNode:
		return n.Name, n.Depth, true
	case *parser.LocalVariableOperatorWriteNode:
		return n.Name, n.Depth, true
	case *parser.LocalVariableOrWriteNode:
		return n.Name, n.Depth, true
	case *parser.LocalVariableAndWriteNode:
		return n.Name, n.Depth, true
	}
	return "", 0, false
}

// noScope is a depth no local is at; one block in, it is that block's own.
const noScope = ^uint32(0)

// rewriteLocals is a copy of n in which use replaces each use of a local of the scope depth levels out.
func rewriteLocals(n parser.Node, depth uint32, use func(parser.Node) parser.Node) parser.Node {
	if n == nil {
		return nil
	}
	switch n.(type) {
	case *parser.DefNode, *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
		return n // a scope that sees no local around it
	case *parser.BlockNode, *parser.LambdaNode:
		depth++
	}
	out := copyFields(reflect.ValueOf(n), depth, use).Interface().(parser.Node) //nolint:forcetypeassert // a copy of n
	if _, d, ok := specLocal(out); ok && d == depth {
		return use(out)
	}
	return out
}

var nodeType_ = reflect.TypeFor[parser.Node]()

// copyFields copies the node ptr points at, its children through rewriteLocals.
func copyFields(ptr reflect.Value, depth uint32, use func(parser.Node) parser.Node) reflect.Value {
	out := reflect.New(ptr.Type().Elem())
	out.Elem().Set(ptr.Elem())
	child := func(v reflect.Value) {
		if v.IsNil() {
			return
		}
		n, _ := v.Interface().(parser.Node)
		if v.Kind() == reflect.Interface {
			v.Set(reflect.ValueOf(rewriteLocals(n, depth, use)))
		} else { // a field of one node type, never a local's
			v.Set(copyFields(v, depth, use))
		}
	}
	for i := range out.Elem().NumField() {
		v := out.Elem().Field(i)
		switch {
		case !v.CanSet():
		case v.Type().Implements(nodeType_):
			child(v)
		case v.Kind() == reflect.Slice && v.Type().Elem().Implements(nodeType_) && !v.IsNil():
			v.Set(reflect.AppendSlice(reflect.MakeSlice(v.Type(), 0, v.Len()), v))
			for j := range v.Len() {
				child(v.Index(j))
			}
		}
	}
	return out
}

// isSpecLoop: a call whose block holds a spec form, or a loop that does: it defines examples.
func isSpecLoop(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	if !ok || c.Receiver == nil {
		return false
	}
	blk, ok := c.Block.(*parser.BlockNode)
	return ok && slices.ContainsFunc(stmtsOf(blk.Body), func(s parser.Node) bool {
		f, ok := s.(*parser.CallNode)
		return ok && f.Receiver == nil && specForms[f.Name] && f.Block != nil || isSpecLoop(s)
	})
}

// unrollSpecLoops replaces each loop that defines examples by its body once per element.
func (c *Compiler) unrollSpecLoops(ctx context.Context, f *File, stmts []parser.Node, lits map[string]parser.Node) []parser.Node {
	var out []parser.Node
	for _, s := range stmts {
		if !isSpecLoop(s) {
			out = append(out, s)
			continue
		}
		loop := s.(*parser.CallNode)          //nolint:forcetypeassert // isSpecLoop
		blk := loop.Block.(*parser.BlockNode) //nolint:forcetypeassert // isSpecLoop
		rows, ok := specRows(loop, lits)
		if !ok {
			c.errorf(f, loop, "`%s` defines examples, so rugaroo must know its elements at compile time: a literal Array, Hash or Range, n.times, a.upto(b), or a name holding one", f.text(specLoopHead(loop)))
		}
		outer := c.specAt
		if outer < 0 {
			c.specAt = loop.Location.StartOffset
		}
		params := c.specLoopParams(f, blk)
		for _, row := range rows {
			body := c.specIteration(ctx, f, loop, blk, params, row)
			for _, s := range c.unrollSpecLoops(ctx, f, body, lits) {
				c.noteLoop(s)
				out = append(out, s)
			}
			if len(out) > specLoopMax {
				c.errorf(f, loop, "a loop that defines more than %d examples is not supported", specLoopMax)
			}
		}
		c.specAt = outer
	}
	return out
}

// topSpecLoop is a top-level `%w[a b].each { |x| describe(x) { } }` unrolled; false for any other statement.
func (c *Compiler) topSpecLoop(ctx context.Context, f *File, n parser.Node) ([]parser.Node, bool) {
	if f.isPrelude() || c.gemFile(f) || !isSpecLoop(n) {
		return nil, false
	}
	return c.unrollSpecLoops(ctx, f, []parser.Node{n}, specLiterals(f, nil)), true
}

// noteLoop records where the outermost loop around the copied statement s starts, once.
func (c *Compiler) noteLoop(s parser.Node) {
	if c.specLoops == nil {
		c.specLoops = map[parser.Node]int{}
	}
	if _, ok := c.specLoops[s]; !ok {
		c.specLoops[s] = c.specAt
	}
}

// loopAt is where the loop that s is a copy from starts, -1 for a statement of no loop.
func (c *Compiler) loopAt(s parser.Node) int {
	if at, ok := c.specLoops[s]; ok {
		return at
	}
	return -1
}

// specLoopHead is where the loop's receiver and name are written.
func specLoopHead(loop *parser.CallNode) parser.Location {
	at := loop.Location
	if loop.MessageLoc != nil {
		at.Length = loop.MessageLoc.StartOffset + loop.MessageLoc.Length - at.StartOffset
	}
	return at
}

// specLoopParams are the names of the loop's block parameters.
func (c *Compiler) specLoopParams(f *File, blk *parser.BlockNode) []string {
	if blk.Parameters == nil {
		return nil
	}
	var names []string
	bp, ok := blk.Parameters.(*parser.BlockParametersNode)
	if ok && bp.Parameters != nil {
		p := bp.Parameters
		ok = len(p.Optionals)+len(p.Posts)+len(p.Keywords) == 0 && p.Rest == nil && p.KeywordRest == nil && p.Block == nil
		for _, r := range p.Requireds {
			rp, plain := r.(*parser.RequiredParameterNode)
			if ok = ok && plain; ok {
				names = append(names, rp.Name)
			}
		}
	}
	if !ok {
		c.errorf(f, blk, "a loop that defines examples takes plain block parameters only")
	}
	return names
}

// specIteration is the loop's body with its parameters bound to row: a literal in place where nothing can tell, else a
// variable of its own, as the block's other locals are.
func (c *Compiler) specIteration(ctx context.Context, f *File, loop *parser.CallNode, blk *parser.BlockNode, params []string, row []parser.Node) []parser.Node {
	if arr, ok := row[0].(*parser.ArrayNode); ok && len(row) == 1 && len(params) > 1 {
		row = arr.Elements // `|a, b|` over pairs
	}
	if len(row) < len(params) {
		c.errorf(f, loop, "a loop that defines examples needs an element for each of its block's parameters")
	}
	at := map[string]parser.Node{}
	var held []string
	for _, l := range blk.Locals {
		i := slices.Index(params, l)
		if i >= 0 && inPlace(row[i]) && !specChanges(blk.Body, l) {
			at[l] = row[i]
			continue
		}
		held = append(held, l)
	}
	var mod string
	hold := func(n parser.Node) parser.Node { return n }
	if len(held) > 0 {
		mod, hold = c.specHolder()
	}
	var inits []parser.Node // the parameters': the loop's elements are all evaluated before it runs
	for i, p := range params {
		if at[p] == nil {
			inits = append(inits, &parser.InstanceVariableWriteNode{Location: parser.Location{StartOffset: c.specAt}, NameLoc: row[i].GetLocation(), Name: "@v_" + p,
				Value: rewriteLocals(row[i], 0, func(n parser.Node) parser.Node { return n })})
		}
	}
	body := rewriteLocals(&parser.BlockNode{Location: blk.Location, Body: blk.Body}, noScope, func(n parser.Node) parser.Node {
		name, _, _ := specLocal(n)
		if lit := at[name]; lit != nil {
			return lit
		}
		return hold(n)
	})
	stmts := stmtsOf(body.(*parser.BlockNode).Body) //nolint:forcetypeassert // a copy of the block
	if mod != "" {
		var first []parser.Node
		first, stmts = c.firstWrites(mod, stmts)
		c.declareHolder(ctx, f, loop.Location, mod, held, append(inits, first...))
	}
	return stmts
}

// inPlace: a literal written where the parameter is read is the same value.
func inPlace(n parser.Node) bool {
	switch n.(type) {
	case *parser.IntegerNode, *parser.FloatNode, *parser.StringNode, *parser.SymbolNode, *parser.NilNode, *parser.TrueNode, *parser.FalseNode,
		*parser.ConstantReadNode, *parser.ConstantPathNode:
		return true
	}
	return false
}

// specChanges: the body assigns the parameter, or may change its String in place or ask which object it is.
func specChanges(body parser.Node, name string) bool {
	named := func(n parser.Node) bool { got, _, ok := specLocal(n); return ok && got == name }
	return anyNode(body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.LocalVariableReadNode:
			return false
		case *parser.CallNode:
			return n.Receiver != nil && named(n.Receiver) && (strAppendFamily[n.Name] || strEditNames[n.Name] || strings.HasSuffix(n.Name, "!") && n.Name != "!" ||
				slices.Contains([]string{"replace", "insert", "prepend", "clear", "setbyte", "force_encoding", "equal?", "object_id", "instance_variable_set", "freeze"}, n.Name))
		}
		return named(n)
	})
}

// specRows are the arguments of each call of the loop's block; false when they are not known here.
func specRows(loop *parser.CallNode, lits map[string]parser.Node) ([][]parser.Node, bool) {
	recv := specLiteral(loop.Receiver, lits)
	args := callArgs(loop)
	var rows [][]parser.Node
	each := func(ns []parser.Node) ([][]parser.Node, bool) {
		for i, e := range ns {
			if isSplat(e) {
				return nil, false
			}
			row := []parser.Node{e}
			if loop.Name == "each_with_index" {
				row = append(row, madeInt(e, int64(i)))
			}
			rows = append(rows, row)
		}
		return rows, true
	}
	ints := func(from, to parser.Node, step int64) ([][]parser.Node, bool) {
		a, ok := from.(*parser.IntegerNode)
		z, ok2 := to.(*parser.IntegerNode)
		if !ok || !ok2 || (z.Value-a.Value)*step >= specLoopMax*2 {
			return nil, false
		}
		var ns []parser.Node
		for i := a.Value; (z.Value-i)*step >= 0; i += step {
			ns = append(ns, madeInt(loop.Receiver, i))
		}
		return each(ns)
	}
	overEach := len(args) == 0 && (loop.Name == "each" || loop.Name == "each_with_index")
	switch r := recv.(type) {
	case *parser.ArrayNode:
		if overEach {
			return each(r.Elements)
		}
	case *parser.HashNode:
		if len(args) != 0 || loop.Name != "each" && loop.Name != "each_pair" {
			return nil, false
		}
		for _, e := range r.Elements {
			a, ok := e.(*parser.AssocNode)
			if !ok {
				return nil, false
			}
			rows = append(rows, []parser.Node{&parser.ArrayNode{Location: a.Location, Elements: []parser.Node{a.Key, a.Value}}})
		}
		return rows, !repeatedKeys(r)
	case *parser.RangeNode:
		if z, ok := r.Right.(*parser.IntegerNode); ok && overEach {
			if r.IsEXCLUDE_END() {
				z = &parser.IntegerNode{Location: z.Location, Value: z.Value - 1}
			}
			return ints(r.Left, z, 1)
		}
	case *parser.IntegerNode:
		switch {
		case loop.Name == "times" && len(args) == 0:
			return ints(&parser.IntegerNode{}, &parser.IntegerNode{Value: r.Value - 1}, 1)
		case loop.Name == "upto" && len(args) == 1:
			return ints(r, args[0], 1)
		case loop.Name == "downto" && len(args) == 1:
			return ints(r, args[0], -1)
		}
	}
	return nil, false
}

// madeInt is an Integer literal at n that the source does not spell: its Location is empty.
func madeInt(n parser.Node, v int64) parser.Node {
	return &parser.IntegerNode{Location: parser.Location{StartOffset: n.GetLocation().StartOffset}, Value: v}
}

// repeatedKeys: a key written twice, of which Ruby keeps one.
func repeatedKeys(h *parser.HashNode) bool {
	seen := map[string]bool{}
	for _, e := range h.Elements {
		var k string
		switch n := e.(*parser.AssocNode).Key.(type) { //nolint:forcetypeassert // specRows checked each
		case *parser.StringNode:
			k = "s" + n.Unescaped.Value
		case *parser.SymbolNode:
			k = "y" + n.Unescaped.Value
		case *parser.IntegerNode:
			k = "i" + strconv.FormatInt(n.Value, 10)
		default:
			return true // not told apart here
		}
		if seen[k] {
			return true
		}
		seen[k] = true
	}
	return false
}

// specLiteral is n, or the literal the name n reads holds, without a `.freeze`.
func specLiteral(n parser.Node, lits map[string]parser.Node) parser.Node {
	for {
		switch x := n.(type) {
		case *parser.ParenthesesNode:
			if in := stmtsOf(x.Body); len(in) == 1 {
				n = in[0]
				continue
			}
		case *parser.CallNode:
			if v := specVar(x); v != "" && len(callArgs(x)) == 0 {
				return lits[v]
			}
			if x.Name == "freeze" && x.Receiver != nil && len(callArgs(x)) == 0 {
				n = x.Receiver
				continue
			}
		case *parser.LocalVariableReadNode:
			return lits[x.Name]
		case *parser.ConstantReadNode:
			return lits[x.Name]
		}
		return n
	}
}

// specLiterals are the literals that a constant of the file, or a local of the describe, holds for good: written once and
// only read by the loops, or with elements that are values.
func specLiterals(f *File, stmts []parser.Node) map[string]parser.Node {
	lits := map[string]parser.Node{}
	note := func(name string, v parser.Node, root parser.Node) {
		v = specLiteral(v, nil)
		var elems []parser.Node
		switch l := v.(type) {
		case *parser.ArrayNode:
			elems = l.Elements
		case *parser.HashNode:
			for _, e := range l.Elements {
				if a, ok := e.(*parser.AssocNode); ok {
					elems = append(elems, a.Key, a.Value)
				}
			}
		}
		if slices.ContainsFunc(elems, func(e parser.Node) bool { return !inPlace(e) }) || !onlyLooped(root, name) {
			return
		}
		lits[name] = v
	}
	if f.Root != nil {
		for _, s := range f.Root.Statements.Body {
			if w, ok := s.(*parser.ConstantWriteNode); ok {
				note(w.Name, w.Value, f.Root)
			}
		}
	}
	for _, s := range stmts {
		if w, ok := s.(*parser.LocalVariableWriteNode); ok {
			note(w.Name, w.Value, &parser.StatementsNode{Body: stmts})
		}
	}
	return lits
}

// onlyLooped: name is written once under root, and otherwise only the receiver of a call that changes nothing, or an
// argument in an example (which runs after every loop has).
func onlyLooped(root parser.Node, name string) bool {
	reads := setOf("each", "each_with_index", "each_pair", "times", "upto", "downto", "size", "length", "first", "last", "map", "include?", "key?", "fetch", "[]", "inspect", "to_s", "join", "freeze")
	is := func(n parser.Node) bool {
		if k, ok := n.(*parser.ConstantReadNode); ok {
			return k.Name == name
		}
		got, _, ok := specLocal(n)
		return ok && got == name
	}
	writes, others := 0, 0
	walkNode(root, func(n parser.Node) (bool, bool) {
		if c, ok := n.(*parser.CallNode); ok && c.Receiver == nil && specForms[c.Name] && c.Name != "describe" && c.Block != nil {
			anyNode(c.Block, func(n parser.Node) bool {
				call, ok := n.(*parser.CallNode)
				if _, _, local := specLocal(n); ok && call.Receiver != nil && is(call.Receiver) && !reads[call.Name] || is(n) && local && !isRead(n) {
					others++
				}
				return false
			})
			return false, false
		}
		switch n := n.(type) {
		case *parser.ConstantWriteNode:
			if n.Name == name {
				writes++
			}
			return false, true
		case *parser.LocalVariableWriteNode:
			if n.Name == name {
				writes++
			}
			return false, true
		case *parser.CallNode:
			if n.Receiver != nil && is(n.Receiver) && reads[n.Name] {
				others--
			}
			return false, true
		}
		if is(n) {
			others++
		}
		return false, true
	})
	return writes == 1 && others == 0
}

func isRead(n parser.Node) bool { _, ok := n.(*parser.LocalVariableReadNode); return ok }

// foldDesc is a description with literals between its pieces, as an unrolled loop's `"runs #{f}"` is.
func foldDesc(n *parser.InterpolatedStringNode) (string, bool) {
	var b strings.Builder
	for _, p := range n.Parts {
		if e, ok := p.(*parser.EmbeddedStatementsNode); ok {
			if e.Statements == nil || len(e.Statements.Body) != 1 {
				return "", false
			}
			p = e.Statements.Body[0]
		}
		switch p := p.(type) {
		case *parser.StringNode:
			b.WriteString(p.Unescaped.Value)
		case *parser.SymbolNode:
			b.WriteString(p.Unescaped.Value)
		case *parser.IntegerNode:
			fmt.Fprint(&b, p.Value)
		case *parser.NilNode:
		case *parser.TrueNode:
			b.WriteString("true")
		case *parser.FalseNode:
			b.WriteString("false")
		default:
			return "", false
		}
	}
	return b.String(), true
}
