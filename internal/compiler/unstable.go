package compiler

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/boot"
)

// What boot captured and a second boot captured differently (a random secret, the time, a process id) is never compiled
// in (decision 626). A define_method capture becomes a cell the program's own call fills; the rest fail closed.

// settleBoot finds those values, by a second boot, and takes them out of opts.boot.
func (o *options) settleBoot(ctx context.Context) error {
	if o.boot == nil || o.bootRaw != nil {
		return nil
	}
	tick := phaseTimer(loadEnv().Timing)
	gems := make([]string, len(o.gemDirs))
	for i, d := range o.gemDirs {
		gems[i] = realPath(d)
	}
	gem := func(path string) bool {
		return slices.ContainsFunc(gems, func(d string) bool { return within(d, realPath(path)) })
	}
	us, err := o.boot.FindUnstable(ctx, func(a, b string) []string { return unstableDefs(ctx, a, b) }, gem, func(reads []boot.EnvRead) bool { return onlyConditions(ctx, o.disk, reads) })
	if err != nil {
		return fmt.Errorf("boot: %w", err)
	}
	tick("boot again")
	o.maskBoot(ctx, us)
	return nil
}

// maskBoot takes the values us names out of opts.boot, and unmaskBoot puts them back.
func (o *options) maskBoot(ctx context.Context, us []boot.Unstable) {
	if o.boot == nil {
		return
	}
	o.bootRaw, o.unstable = o.boot, us
	o.boot = maskedBoot(ctx, o.boot, us)
}

func (o *options) unmaskBoot() {
	if o.bootRaw != nil {
		o.boot, o.bootRaw, o.unstable = o.bootRaw, nil, nil
	}
}

func maskedBoot(ctx context.Context, m *boot.Manifest, us []boot.Unstable) *boot.Manifest {
	return m.Mask(us, func(src string, drop []boot.Unstable) string { return dropDefs(ctx, src, drop) })
}

// onlyConditions reports that every one of reads, of one variable, asks no more than whether it is set: the program can
// have its value nowhere. A line that names ENV in any other way is not one.
func onlyConditions(ctx context.Context, d *disk, reads []boot.EnvRead) bool {
	p, err := sharedParser()
	if err != nil {
		return false
	}
	files := map[string]*File{}
	for _, r := range reads {
		f := files[r.File]
		if f == nil {
			src, rerr := d.readFile(r.File)
			if rerr != nil {
				return false
			}
			f, err = parseFile(ctx, p, r.File, src, originSource)
			if err != nil || f.Root == nil {
				return false
			}
			files[r.File] = f
		}
		asks, envs := setQuestions(f, r.Name), 0
		if anyNode(f.Root, func(n parser.Node) bool {
			if !isTopConstNamed(n, "ENV") || f.line(n.GetLocation().StartOffset) != r.Line {
				return false
			}
			envs++
			return !asks[n.GetLocation().StartOffset]
		}) || envs == 0 {
			return false
		}
	}
	return true
}

// setQuestions are the offsets of f's ENV constants whose read of name goes into a condition and no further: `ENV["X"]`,
// `ENV.fetch("X", nil)` or false, and `ENV.key?("X")`, alone or under `!`, `&&` and `||`.
func setQuestions(f *File, name string) map[int]bool {
	out := map[int]bool{}
	var cond func(n parser.Node)
	cond = func(n parser.Node) {
		switch n := n.(type) {
		case *parser.ParenthesesNode:
			if body, ok := n.Body.(*parser.StatementsNode); ok && len(body.Body) == 1 {
				cond(body.Body[0])
			}
		case *parser.AndNode:
			cond(n.Left)
			cond(n.Right)
		case *parser.OrNode:
			cond(n.Left)
			cond(n.Right)
		case *parser.CallNode:
			args := callArgs(n)
			if n.Name == "!" && n.Receiver != nil && len(args) == 0 {
				cond(n.Receiver)
				return
			}
			if n.Receiver == nil || n.Block != nil || !isTopConstNamed(n.Receiver, "ENV") || len(args) == 0 {
				return
			}
			if key, ok := args[0].(*parser.StringNode); !ok || key.Unescaped.Value != name {
				return
			}
			switch n.Name {
			case "[]", "key?", "has_key?", "include?", "member?":
			case "fetch":
				if len(args) != 2 {
					return
				}
				switch args[1].(type) {
				case *parser.NilNode, *parser.FalseNode:
				default:
					return
				}
			default:
				return
			}
			out[n.Receiver.GetLocation().StartOffset] = true
		}
	}
	walkNode(f.Root, func(n parser.Node) (bool, bool) {
		switch n := n.(type) {
		case *parser.IfNode:
			cond(n.Predicate)
		case *parser.UnlessNode:
			cond(n.Predicate)
		}
		return false, true
	})
	return out
}

// evalDefs are an eval's source and the defs in it, outermost only; nil when it does not parse.
func evalDefs(ctx context.Context, src string) (*File, []*parser.DefNode) {
	p, err := sharedParser()
	if err != nil {
		return nil, nil
	}
	f, err := parseFile(ctx, p, "eval", []byte(src), originSource)
	if err != nil || f.Root == nil {
		return nil, nil
	}
	var out []*parser.DefNode
	walkNode(f.Root, func(n parser.Node) (bool, bool) {
		d, ok := n.(*parser.DefNode)
		if ok {
			out = append(out, d)
		}
		return false, !ok
	})
	return f, out
}

// defBodies cuts the bodies of f's defs that pick chooses out of its source, putting text in their place.
func defBodies(f *File, defs []*parser.DefNode, pick func(*parser.DefNode) bool, text func(*parser.DefNode) string) string {
	var edits []textEdit
	for _, d := range defs {
		if d.Body != nil && pick(d) {
			edits = append(edits, textEdit{d.Body.GetLocation(), text(d)})
		}
	}
	return editText(f, parser.Location{Length: len(f.Src)}, edits)
}

// unstableDefs names the defs of a whose bodies b has otherwise, or "" when the two differ anywhere else.
func unstableDefs(ctx context.Context, a, b string) []string {
	fa, as := evalDefs(ctx, a)
	fb, bs := evalDefs(ctx, b)
	all := func(*parser.DefNode) bool { return true }
	blank := func(*parser.DefNode) string { return "nil" }
	if fa == nil || fb == nil || len(as) != len(bs) || defBodies(fa, as, all, blank) != defBodies(fb, bs, all, blank) {
		return []string{""}
	}
	var out []string
	for i, d := range as {
		if d.Body == nil || bs[i].Body == nil { // equal but for the bodies, so neither has one
			continue
		}
		if fa.text(d.Body.GetLocation()) != fb.text(bs[i].Body.GetLocation()) && !slices.Contains(out, d.Name) {
			out = append(out, d.Name)
		}
	}
	return out
}

// unstableEvalText is what the body dropDefs writes says, and how noteUnsetEval finds it.
const unstableEvalText = " was evaluated from a String that holds a value the program must have at start"

// dropDefs is src with the defs drop names raising instead of what they held.
func dropDefs(ctx context.Context, src string, drop []boot.Unstable) string {
	of := map[string][]boot.EnvRead{}
	for _, u := range drop {
		of[u.Name] = u.Env
	}
	f, defs := evalDefs(ctx, src)
	if _, outside := of[""]; f == nil || outside {
		return boot.UnstableLit("")
	}
	return defBodies(f, defs, func(d *parser.DefNode) bool { _, ok := of[d.Name]; return ok }, func(d *parser.DefNode) string {
		return unstableRaise(d.Name+unstableEvalText, of[d.Name])
	})
}

// unstableRaise is Ruby that raises where a value boot could not keep would have been read.
func unstableRaise(what string, env []boot.EnvRead) string {
	return "raise(::NotImplementedError, " + rubyQuote("rugaroo: "+what+" ("+unstableOf(env, false)+"), so it is not compiled in (decision "+unstableDecision(env)+")") + ")"
}

// unstableOf says what a value is made from: the environment variables boot knows of, by name only, else what it may be.
func unstableOf(env []boot.EnvRead, lines bool) string {
	if len(env) == 0 {
		return "a random value, the time, a process id, the host's name or an environment variable"
	}
	var out []string
	for _, e := range env {
		t := e.String()
		if lines {
			t += ", read at " + e.Loc.String()
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return strings.Join(out, " and ")
}

func unstableDecision(env []boot.EnvRead) string {
	if len(env) == 0 {
		return "626"
	}
	return "628"
}

// bootEnvOf are the variables Mask says e's local name comes from.
func bootEnvOf(e boot.MethodInfo, name string) []boot.EnvRead {
	for _, u := range e.EnvCaptures {
		if u.Name == name {
			return u.Env
		}
	}
	return nil
}

func hasUnstable(e boot.MethodInfo) bool {
	for _, lit := range e.Captures {
		if _, ok := boot.IsUnstable(lit); ok {
			return true
		}
	}
	return false
}

// dmStore is one unstable local of one method a define_method call made: the call stores it in the cell the method reads.
type dmStore struct {
	entry boot.MethodInfo
	local string
	id    int // the local's in dmCells
}

// dmStores are the define_method calls that fill cells, in the order boot made their methods.
type dmStores struct {
	sites []*dmSite
	at    map[*parser.CallNode][]dmStore
}

// add notes that site's call stores e's unstable local name in cell id. A passed Proc's locals the call cannot name.
func (ds *dmStores) add(c *Compiler, site *dmSite, e boot.MethodInfo, name string, id int) {
	if e.Block != "" {
		c.neverStored(site, e, name)
		return
	}
	if slices.ContainsFunc(ds.at[site.call], func(d dmStore) bool { return d.id == id && d.entry.Owner == e.Owner && d.entry.Name == e.Name }) {
		return // read more than once in the block
	}
	if ds.at == nil {
		ds.at = map[*parser.CallNode][]dmStore{}
	}
	if ds.at[site.call] == nil {
		ds.sites = append(ds.sites, site)
	}
	ds.at[site.call] = append(ds.at[site.call], dmStore{entry: e, local: name, id: id})
}

// ownUnstableCells gives each unstable capture that no block assigns a cell of its own, whatever variable it was: a def
// keeps the value its local had when it was made (decision 198). written are the variables some block assigns, which
// keep decision 611's shared one.
func ownUnstableCells(entries []boot.MethodInfo, written map[int]bool) []boot.MethodInfo {
	out := slices.Clone(entries)
	next := -1
	for i, e := range out {
		if !hasUnstable(e) {
			continue
		}
		cells := make(map[string]int, len(e.Cells))
		for name, id := range e.Cells {
			cells[name] = id
		}
		for _, name := range slices.Sorted(keysOf(e.Captures)) {
			if _, ok := boot.IsUnstable(e.Captures[name]); ok && !written[cells[name]] {
				cells[name] = next
				written[next] = true
				next--
			}
		}
		out[i].Cells = cells
	}
	return out
}

// neverStored notes a method whose unstable local no call of the program can fill: it raises, unless a class method
// that sets it at run time answers first (Sinatra's `set :session_secret, SecureRandom.hex(64)`; decision 605).
func (c *Compiler) neverStored(site *dmSite, e boot.MethodInfo, local string) {
	c.noteUnset(srcPos{site.file, site.file.line(site.call.Location.StartOffset)}, e.Owner, e.Name, e.Singleton, "its local "+local, bootEnvOf(e, local))
}

func unsetKey(owner, name string, singleton bool) string {
	if singleton {
		return owner + "." + name
	}
	return owner + "#" + name
}

func (c *Compiler) noteUnset(at srcPos, owner, name string, singleton bool, what string, env []boot.EnvRead) {
	if c.dmUnset == nil {
		c.dmUnset = map[string]string{}
	}
	k := unsetKey(owner, name, singleton)
	if len(env) > 0 {
		c.dmUnset[k] = fmt.Sprintf("%s: %s reads a value made from %s (%s), which rugaroo cannot compute at start here: calling it raises NotImplementedError (decision 628)",
			at, k, unstableOf(env, true), what)
		return
	}
	c.dmUnset[k] = fmt.Sprintf("%s: %s reads a value Ruby makes anew each run (%s: random, the time, a process id, the host's name or an environment variable), which rugaroo cannot compute at start here: calling it raises NotImplementedError (decision 626)",
		at, k, what)
}

// noteKept notes a method that keeps boot's value of a local its line may have made from the environment: neither boot
// had it otherwise, and no call can fill it.
func (c *Compiler) noteKept(site *dmSite, e boot.MethodInfo) {
	for _, u := range e.EnvCaptures {
		if !u.Soft || e.Block == "" || !slices.ContainsFunc(dmUses(site.block), func(d dmUse) bool { return d.name == u.Name }) {
			continue
		}
		if c.dmUnset == nil {
			c.dmUnset = map[string]string{}
		}
		k := unsetKey(e.Owner, e.Name, e.Singleton)
		if c.dmUnset[k] == "" {
			c.dmUnset[k] = fmt.Sprintf("%s: %s may be made from %s: it stays as on the build machine (decision 628)",
				srcPos{site.file, site.file.line(site.call.Location.StartOffset)}, k, unstableOf(u.Env, true))
		}
	}
}

// noteUnsetEval is neverStored for the defs Mask emptied in an eval's source.
func (c *Compiler) noteUnsetEval(at srcPos, e boot.EvalInfo, sf *File) {
	if !strings.Contains(e.Source, unstableEvalText) {
		return
	}
	anyNode(sf.Root, func(n parser.Node) bool {
		if d, ok := n.(*parser.DefNode); ok && d.Body != nil && strings.Contains(sf.text(d.Body.GetLocation()), unstableEvalText) {
			var env []boot.EnvRead
			for _, u := range e.Unstable {
				if u.Name == d.Name {
					env = u.Env
				}
			}
			c.noteUnset(at, e.Self, d.Name, d.Receiver != nil || e.Kind == "instance_eval", "part of the String it is evaluated from", env)
		}
		return false
	})
}

// warnUnset warns of the methods neverStored noted that no slot answers. It is the user's to know even of a gem: the
// program compiles and then raises.
func (c *Compiler) warnUnset(us []boot.Unstable) {
	for _, u := range us {
		switch u.Kind {
		case boot.UnstableFixed:
			c.addWarning(nil, fmt.Sprintf("%s: the gems do not load with another value of %s: what they make of it as they load may stay as on the build machine (decision 628)", u.Env[0].Loc, u.Env[0]))
		case boot.UnstableSwitch:
			c.addWarning(nil, fmt.Sprintf("%s: %s decides what code the gems evaluate as they load: compiled as on the build machine (decision 628)", u.Env[0].Loc, u.Env[0]))
		case boot.UnstableClass:
			c.addWarning(nil, u.Name+": which class it names depends on the environment, and stays as on the build machine (decision 628)")
		}
	}
	for _, k := range slices.Sorted(keysOf(c.dmUnset)) {
		c.addWarning(nil, c.dmUnset[k])
	}
}

func keysOf[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// unstableCellLit is the cell of an unstable capture before the program's call fills it: empty, so a read of it raises.
func unstableCellLit(cls string) string {
	if cls == "" {
		cls = "untyped"
	}
	return "[] #: Array[" + cls + "]"
}

// storeUnstable has the define_method call at site put the unstable locals it closes over in their cells. One call
// makes many methods (a `setting` macro's), so a class method of the first one's owner picks the cells by the class and
// the name the call was given: both are known here, and no table is kept at run time.
func (c *Compiler) storeUnstable(ctx context.Context, site *dmSite, stores []dmStore) {
	call := site.call
	args := callArgs(call)
	kind := call.Name
	if !strings.HasPrefix(kind, "define_") { // send(:define_method, name)
		kind, _ = symbolName(args[0])
		args = args[1:]
	}
	if len(args) == 0 {
		return
	}
	owner := call.Receiver
	singleton := kind == "define_singleton_method"
	if r, ok := owner.(*parser.CallNode); ok && r.Name == "singleton_class" && len(callArgs(r)) == 0 {
		owner, singleton = r.Receiver, true
	}
	if owner == nil {
		owner = &parser.SelfNode{Location: call.Location}
	}
	var locals []string
	arms := map[string]*strings.Builder{}
	var names []string
	for _, s := range stores {
		if s.entry.Singleton != singleton {
			c.neverStored(site, s.entry, s.local)
			continue // a define_method where self is a singleton class: the cell stays empty, and the method raises
		}
		if !slices.Contains(locals, s.local) {
			locals = append(locals, s.local)
		}
		if arms[s.entry.Name] == nil {
			arms[s.entry.Name] = &strings.Builder{}
			names = append(names, s.entry.Name)
		}
		fmt.Fprintf(arms[s.entry.Name], "    %s[0] = __rugaroo_c%d if __rugaroo_k == ::%s\n", c.dmCells[s.id], slices.Index(locals, s.local), s.entry.Owner)
	}
	if len(names) == 0 {
		return
	}
	name := fmt.Sprintf("__rugaroo_dmstore_%d", c.dmStoreSeq)
	c.dmStoreSeq++
	var src strings.Builder
	fmt.Fprintf(&src, "#: (untyped, untyped%s) -> void\ndef self.%s(__rugaroo_k, __rugaroo_n", strings.Repeat(", untyped", len(locals)), name)
	for i := range locals {
		fmt.Fprintf(&src, ", __rugaroo_c%d", i)
	}
	src.WriteString(")\n  case __rugaroo_n.to_s\n")
	for _, n := range names {
		fmt.Fprintf(&src, "  when %s\n%s", rubyQuote(n), arms[n])
	}
	src.WriteString("  end\n  nil\nend\n")
	home := c.classes[stores[0].entry.Owner]
	sf, def := c.synthDef(ctx, site.file, call, "define_method store", src.String(), synthOpt{Origin: originSource, Pin: true})
	home.singletonDefs = append(home.singletonDefs, singletonDef{node: def, scope: site.scope, file: sf})
	c.keepNames = append(c.keepNames, name)
	loc := call.Location
	vals := []parser.Node{owner, args[0]}
	for _, l := range locals {
		vals = append(vals, &parser.LocalVariableReadNode{Location: loc, Name: l})
	}
	if c.smSites == nil {
		c.smSites = map[*parser.CallNode]*parser.CallNode{}
	}
	c.smSites[call] = &parser.CallNode{Location: loc, Receiver: absConstPath(home.RubyName, loc), Name: name, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: vals}}
}

// constSetWrite is a module body's `const_set(:NAME, value)`, whose value boot found unstable, as the `NAME = value` it is.
func (c *Compiler) constSetWrite(f *File, n *parser.CallNode) parser.Node {
	args := callArgs(n)
	if n.Name != "const_set" || n.Receiver != nil && !isSelfNode(n.Receiver) || len(args) != 2 || !c.unstableConsts[c.callLoc(f, n)] {
		return n
	}
	name, ok := symbolName(args[0])
	if !ok {
		return n
	}
	at := args[0].GetLocation()
	return &parser.ConstantWriteNode{Location: n.Location, Name: name, NameLoc: at, Value: args[1], OperatorLoc: at}
}

func (c *Compiler) callLoc(f *File, n *parser.CallNode) boot.Loc {
	loc := n.Location
	if n.MessageLoc != nil {
		loc = *n.MessageLoc
	}
	return f.bootLoc(loc.StartOffset)
}

// noteUnstableConsts keeps where boot's const_sets of an unstable value are, before any file is collected.
func (c *Compiler) noteUnstableConsts(m *boot.Manifest) {
	c.unstableConsts = map[boot.Loc]bool{}
	if m == nil {
		return
	}
	for _, e := range m.Evals {
		if e.Unstable == nil {
			continue
		}
		if f, ln := c.callerFile(e.Caller); f != nil {
			c.unstableConsts[boot.Loc{File: f.path, Line: ln}] = true
		}
	}
}

// unstableConst reads a const_set record whose value Mask took out: the constant's name.
func unstableConst(e boot.EvalInfo) (name string, ok bool) {
	if e.Kind != "const_set" {
		return "", false
	}
	name, lit, _ := strings.Cut(e.Source, " = ")
	_, ok = boot.IsUnstable(strings.TrimSpace(lit))
	return name, ok
}

// refuseUnstableConst fails a program that names a constant only a computed const_set makes, of a value Ruby makes anew
// each run. One the module body assigned (constSetWrite), or that nothing names, is no error.
func (c *Compiler) refuseUnstableConst(f *File, ln int, e boot.EvalInfo, name string) {
	if c.consts[e.Self+"::"+name] != nil {
		return
	}
	for _, pf := range c.parsed {
		if anyNode(pf.Root, func(n parser.Node) bool {
			switch n := n.(type) {
			case *parser.ConstantReadNode:
				return n.Name == name
			case *parser.ConstantPathNode:
				return n.Name != nil && *n.Name == name
			}
			return false
		}) {
			c.errorAt(srcPos{f, ln}, "const_set of %s::%s: its value is made as the gem loads (%s), so it cannot be compiled in; assign it as `%s = ...` (decision %s)", e.Self, name, unstableOf(e.Unstable[0].Env, true), name, unstableDecision(e.Unstable[0].Env))
		}
	}
}

// readsEnv reports a condition that names ENV, or one boot found the environment to decide: the program evaluates it
// (decision 628).
func (c *Compiler) readsEnv(f *File, n parser.Node) bool {
	var pred parser.Node
	switch n := n.(type) {
	case *parser.IfNode:
		pred = n.Predicate
	case *parser.UnlessNode:
		pred = n.Predicate
	case *parser.CaseNode:
		pred = n.Predicate
	}
	if !c.gemFile(f) || c.bootBranches == nil {
		return false
	}
	return c.bootBranches[f.branchKey(n.GetLocation().StartOffset)].Env || pred != nil && anyNode(pred, func(x parser.Node) bool { return isTopConstNamed(x, "ENV") })
}

// runsByEnv reports a load-time if or unless the program decides by its own environment. One that declares or loads code
// cannot be: the closed world has one answer, boot's.
func (c *Compiler) runsByEnv(f *File, n parser.Node, scope []*Class) bool {
	if !c.readsEnv(f, n) || declares(n) || anyNode(n, func(x parser.Node) bool {
		call, ok := x.(*parser.CallNode)
		return ok && loadsCode[call.Name]
	}) {
		return false
	}
	var pred parser.Node
	switch n := n.(type) {
	case *parser.IfNode:
		pred = n.Predicate
	case *parser.UnlessNode:
		pred = n.Predicate
	}
	_, folds := c.foldCond(f, pred, scope)
	return !folds
}

// topBranch is takenBranch at a file's top level, but for a branch the program decides by its environment.
func (c *Compiler) topBranch(f *File, n parser.Node) ([]parser.Node, bool) {
	if c.runsByEnv(f, n, nil) {
		return nil, false
	}
	return c.takenBranch(f, n, nil)
}

// loadsCode are calls that bring files or methods into the program, beside classBodyDecls.
var loadsCode = map[string]bool{
	"require": true, "require_relative": true, "load": true, "autoload": true, "eval": true, "class_eval": true, "module_eval": true,
	"instance_eval": true, "define_method": true, "define_singleton_method": true, "const_set": true, "include": true, "extend": true, "prepend": true,
}

// warnEnvBranch says that a branch the environment decides was compiled as the build machine's.
func (c *Compiler) warnEnvBranch(f *File, n parser.Node) {
	if c.readsEnv(f, n) {
		c.addWarning(nil, fmt.Sprintf("%s: this condition reads the environment as the gem loads, and what it guards declares or loads code: compiled as on the build machine (decision 628)",
			srcPos{f, f.line(n.GetLocation().StartOffset)}))
	}
}
