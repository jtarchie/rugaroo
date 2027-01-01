package compiler

import (
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// The fallback's walk (decision 619) follows a String out of a block: as the value of the call that runs the block, of the
// yield in the program's own method, or of a proc's call. The typed walk leaves those opaque, and so refuses them.

// sfAnswersBlock are the core methods whose value is their literal block's.
var sfAnswersBlock = setOf("catch", "synchronize", "open", "timeout", "chdir", "mktmpdir", "handle_interrupt", "instance_eval", "instance_exec", "class_eval", "class_exec", "module_eval", "module_exec")

// sfRunners hold a block whose value a later call answers, by the class that makes one.
var sfRunners = map[string]map[string]bool{
	"Proc":   setOf("call", "()", "[]", "yield", "==="),
	"Thread": setOf("value"),
	"Fiber":  setOf("resume"),
}

// blockValue is the value of a call that runs its literal block, whose own value is val.
func (s *strFlow) blockValue(c *sfCall, val []int) ([]int, bool) {
	if !s.loose {
		return nil, false
	}
	for _, def := range s.blockTakers(c) {
		s.edge(val, s.answer(def))
	}
	n := c.n
	switch {
	case c.known:
		return nil, false
	case n.Name == "catch" && kernelRecv(n):
		return append(slices.Clone(val), s.thrown(catchName(n))), true
	case loopCall(n):
		return val, true // its breaks
	case sfAnswersBlock[n.Name]:
		return val, true
	case (n.Name == "proc" || n.Name == "lambda") && n.Receiver == nil:
		return s.runner(n, "Proc", val), true
	case n.Name == "new" || n.Name == "start" || n.Name == "fork":
		if k, ok := n.Receiver.(*parser.ConstantReadNode); ok && sfRunners[k.Name] != nil {
			return s.runner(n, k.Name, append(slices.Clone(val), s.passed())), true
		}
	}
	return nil, false
}

// runner is the Proc, Thread or Fiber n makes; its elements are what its block answers.
func (s *strFlow) runner(n parser.Node, class string, val []int) []int {
	r := s.place(sfPlace{kind: sfAnon, name: "the block of " + s.text(n), node: n, class: class})
	s.edge(val, s.elemOf(r))
	return []int{r}
}

// ranValue is the value of a call that runs the block its receiver holds.
func (s *strFlow) ranValue(c *sfCall) ([]int, bool) {
	if !s.loose || c.n.Receiver == nil {
		return nil, false
	}
	for class, calls := range sfRunners {
		if calls[c.n.Name] && s.holds(c.recv, class) {
			return s.elems(c.recv), true
		}
	}
	return nil, false
}

// holds reports that an object of the core class made in the program flows into one of places.
func (s *strFlow) holds(places []int, class string) bool {
	seen := map[int]bool{}
	for todo := slices.Clone(places); len(todo) > 0; {
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		if s.places[p].kind == sfAnon && s.places[p].class == class {
			return true
		}
		todo = append(todo, s.in[p]...)
	}
	return false
}

// answer is the place of what the blocks given to def answer, its yields' value.
func (s *strFlow) answer(def *sfDef) int {
	if def.answer == 0 {
		def.answer = s.place(sfPlace{kind: sfAnon, name: "what the block of " + def.node.Name + " answers", node: def.node})
	}
	return def.answer
}

// thrown is the place of what is thrown to a tag, "" for one the syntax does not name.
func (s *strFlow) thrown(tag string) int {
	if s.throws == nil {
		s.throws = map[string]int{}
	}
	if s.throws[tag] == 0 {
		s.throws[tag] = s.place(sfPlace{kind: sfAnon, name: "what is thrown to " + tag})
	}
	return s.throws[tag]
}

// passed is the place of what the program's `Fiber.yield`s hand their resumer.
func (s *strFlow) passed() int { return s.thrown("Fiber.yield") }

func catchName(n *parser.CallNode) string {
	if sym, ok := firstArg(callArgs(n)).(*parser.SymbolNode); ok {
		return ":" + sym.Unescaped.Value
	}
	return ""
}

// noteThrow moves what a throw or a `Fiber.yield` passes to where it comes out.
func (s *strFlow) noteThrow(c *sfCall) {
	n := c.n
	if k, ok := n.Receiver.(*parser.ConstantReadNode); s.loose && ok && k.Name == "Fiber" && n.Name == "yield" && len(c.args) == 1 {
		s.edge(c.args[0], s.passed())
	}
	if !s.loose || n.Name != "throw" || !kernelRecv(n) || len(c.args) != 2 {
		return
	}
	s.edge(c.args[1], s.thrown(catchName(n)))
}

// joinThrows lets a tag held in a value be any: such a throw may reach each catch, and such a catch each throw.
func (s *strFlow) joinThrows() {
	if s.throws[""] == 0 {
		return
	}
	for tag, p := range s.throws {
		if tag != "" && tag != "Fiber.yield" {
			s.edge([]int{p}, s.throws[""])
			s.edge([]int{s.throws[""]}, p)
		}
	}
}

// leaveBlock is a `next v` or `break v`, whose v is the value of the block, or of the loop, it leaves.
func (s *strFlow) leaveBlock(args *parser.ArgumentsNode, brk bool) []int {
	if args == nil || len(args.Arguments) != 1 {
		return nil
	}
	v := s.eval(args.Arguments[0])
	sc := s.scopes[len(s.scopes)-1]
	if brk {
		sc.broke = append(sc.broke, v...)
	} else {
		sc.nexts = append(sc.nexts, v...)
	}
	return nil
}

func loopCall(n *parser.CallNode) bool { return n.Name == "loop" && kernelRecv(n) }

// passBlock walks a call's `&blk`: the callee's yields answer what blk does. False for any other block argument.
func (s *strFlow) passBlock(c *sfCall) bool {
	ba, ok := c.n.Block.(*parser.BlockArgumentNode)
	if !ok || !s.loose || ba.Expression == nil {
		return false
	}
	if blk := s.eval(ba.Expression); blk != nil {
		for _, def := range s.blockTakers(c) {
			s.edge(s.elems(blk), s.answer(def))
		}
	}
	return true
}

// blockTakers are the program's methods a call's block may go to: for `C.new { }`, an initialize.
func (s *strFlow) blockTakers(c *sfCall) []*sfDef {
	if c.n.Name == "new" && c.n.Receiver != nil {
		return s.defs["initialize"]
	}
	return c.user
}

// blockParam declares def's `&b`, a Proc that answers what the blocks given to def do.
func (s *strFlow) blockParam(def *sfDef, name string, n parser.Node) {
	r := s.place(sfPlace{kind: sfAnon, name: "the block of " + def.node.Name, node: n, class: "Proc"})
	s.edge([]int{s.answer(def)}, s.elemOf(r))
	id := s.place(sfPlace{kind: sfLocal, name: name, node: n, param: -1})
	s.edge([]int{r}, id)
	s.scopes[len(s.scopes)-1].vars[name] = id
}
