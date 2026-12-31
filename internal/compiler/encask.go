package compiler

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Where two Strings are compared, looked up or grouped and the walk saw them made in two encodings (decision 657): equal
// bytes are one String here, and two in Ruby. Code generation answers as Ruby where it is sure of both sides
// (encCompare, encLookup) and says so in Compiler.encAsked; what is left warns.

type encSet map[string]bool

func (a encSet) add(b encSet) {
	for enc := range b {
		a[enc] = true
	}
}

// mixed: the bytes alone do not say whether two of them are one.
func (a encSet) mixed() bool {
	return len(a) > 1
}

// encSite is a comparison that is not a call: a `when`, a pattern, `h[k] ||= v`, a Hash literal.
type encSite struct {
	file  *File
	key   strKey
	n     parser.Node
	op    string
	mine  []int
	its   []int
	text  bool // its holds a literal of text past ASCII, which has no place in a pattern
	hash  bool // mine is a Hash, whose keys are asked
	alone bool // mine are compared with each other
}

// encAsks is what binFlow hands compileBin: a warning for each site whose sides may be in two encodings.
type encAsks struct {
	warn  map[strKey]string
	asked map[strKey]bool // the sites the second compile answers as Ruby does
}

// left is the warnings of the sites the second compile did not settle, in the order of the source.
func (a *encAsks) left() []string {
	if a == nil {
		return nil
	}
	keys := slices.SortedFunc(maps.Keys(a.warn), func(x, y strKey) int {
		if c := strings.Compare(x.file, y.file); c != 0 {
			return c
		}
		return x.off - y.off
	})
	var out []string
	for _, k := range keys {
		if w := a.warn[k]; !a.asked[k] && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// noteAsked: the comparison n, whose operands are the others, is compiled as Ruby answers it.
func (f *fctx) noteAsked(nodes ...parser.Node) {
	if f.c.encAsks == nil {
		return
	}
	for _, n := range nodes {
		if x, ok := n.(*exprNode); ok {
			n = x.Node
		}
		if n != nil {
			f.c.encAsks.asked[f.encKeyOf(n)] = true
		}
	}
}

// The methods that compare Strings, by what of the receiver and the arguments they compare.
var (
	encOrders = setOf("<", "<=", ">", ">=", "between?", "clamp")
	// an element (a Set's too) with the arguments
	encElemAsks = setOf("include?", "member?", "index", "find_index", "rindex", "count", "delete", "delete?", "add", "add?", "===", "any?", "none?", "one?", "all?", "grep", "grep_v", "assoc", "rassoc", "contain?")
	// the elements with the arguments' elements
	encSetAsks = setOf("-", "&", "|", "^", "union", "difference", "intersection", "intersect?", "disjoint?", "subset?", "superset?", "proper_subset?", "proper_superset?", "subtract")
	// the elements, or what the block makes of them, with each other
	encGroups = setOf("uniq", "uniq!", "tally", "to_set", "group_by", "to_h")
	// a Hash's keys with the first argument, with all of them, with their keys
	encKeyAsks    = setOf("[]", "[]=", "store", "key?", "has_key?", "include?", "member?", "delete", "fetch", "dig", "assoc")
	encKeysAsks   = setOf("values_at", "fetch_values", "slice", "except")
	encMergeAsks  = setOf("merge", "merge!", "update")
	encValueAsks  = setOf("value?", "has_value?", "key", "rassoc")
	encRehashAsks = setOf("invert")
)

// encReach is the encodings a String at each place may have been made in. One that can only be ASCII is in none.
type encReach struct {
	s    *strFlow
	encs map[int]string
	at   map[int]encSet
	in   map[int][]int // each place's origins
}

func (s *strFlow) encReach(encs map[int]string) *encReach {
	r := &encReach{s: s, encs: encs, at: map[int]encSet{}, in: map[int][]int{}}
	for _, e := range s.edges {
		r.in[s.find(e.to)] = append(r.in[s.find(e.to)], s.find(e.from))
	}
	r.feeds()
	to := s.maybeTo(true)
	edited := s.editedPlaces()
	var todo []int
	give := func(p int, encs encSet) {
		if r.at[p] == nil {
			r.at[p] = encSet{}
		}
		if n := len(r.at[p]); len(encs) > 0 {
			if r.at[p].add(encs); len(r.at[p]) > n {
				todo = append(todo, p)
			}
		}
	}
	for _, p := range slices.Sorted(maps.Keys(s.bin.made)) {
		if c, ok := s.places[p].node.(*parser.CallNode); ok && isStringNew(c) { // takes the encoding of what is appended
			continue
		}
		if !r.madeASCII(p, edited) {
			give(s.find(p), encSet{s.bin.made[p]: true})
		}
	}
	for _, e := range s.bin.edits { // force_encoding: every name of the String
		if e.enc == "" {
			continue
		}
		for _, p := range e.recv {
			if !r.onlyASCII(p, 0) {
				give(s.find(p), encSet{e.enc: true})
			}
		}
	}
	for len(todo) > 0 {
		p := todo[0]
		todo = todo[1:]
		for _, q := range to[p] {
			give(q, r.at[p])
		}
	}
	return r
}

// editedPlaces is every name of a String that is appended to or changed in place.
func (s *strFlow) editedPlaces() map[int]bool {
	both := map[int][]int{}
	for _, e := range s.edges {
		a, z := s.find(e.from), s.find(e.to)
		both[a], both[z] = append(both[a], z), append(both[z], a)
	}
	out := map[int]bool{}
	var todo []int
	for _, e := range s.bin.edits {
		if e.enc == "" { // a retag changes no byte
			todo = append(todo, e.recv...)
		}
	}
	for len(todo) > 0 {
		p := s.find(todo[len(todo)-1])
		todo = todo[:len(todo)-1]
		if !out[p] {
			out[p] = true
			todo = append(todo, both[p]...)
		}
	}
	return out
}

// encASCIIKept are the methods whose String has the receiver's characters, or nothing past ASCII where it has none.
var encASCIIKept = setOf("b", "force_encoding", "encode", "dup", "+@", "-@", "clone", "itself", "to_s", "freeze", "upcase", "downcase", "capitalize", "swapcase", "reverse", "strip", "chomp", "succ")

// madeASCII: the String made at p is ASCII whatever runs: `"abc".b`.
func (r *encReach) madeASCII(p int, edited map[int]bool) bool {
	return !edited[r.s.find(p)] && r.onlyASCII(p, 0)
}

func (r *encReach) onlyASCII(p, depth int) bool {
	pl := r.s.places[p]
	if depth > 8 {
		return false
	}
	switch n := pl.node.(type) {
	case *parser.StringNode:
		return isASCII(n.Unescaped.Value)
	case *parser.CallNode:
		c := r.s.bin.callOf[n]
		all := func(places []int) bool {
			return !slices.ContainsFunc(places, func(q int) bool { return !r.onlyASCII(q, depth+1) })
		}
		switch {
		case packsASCII(n):
			return true
		case c == nil && n.Name == "new": // String.new, String.new("lit")
			args := callArgs(n)
			return len(args) == 0 || asciiLit(args[0])
		}
		return c != nil && len(c.recv) > 0 && encASCIIKept[n.Name] && len(c.user) == 0 && all(c.recv)
	}
	from := r.in[r.s.find(p)]
	return pl.kind == sfLocal && pl.def == nil && len(from) > 0 && !slices.ContainsFunc(from, func(q int) bool { return !r.onlyASCII(q, depth+1) })
}

// isStringNew: `String.new`, a buffer in no encoding to speak of until something is appended.
func isStringNew(n *parser.CallNode) bool {
	return n.Name == "new" && isTopConst(n.Receiver, "String") && len(callArgs(n)) == 0
}

// packsASCII: `[s].pack("m")`, Base64, uuencode, hex and quoted-printable answer ASCII whatever they are given.
func packsASCII(n *parser.CallNode) bool {
	args := callArgs(n)
	if n.Name != "pack" || len(args) == 0 {
		return false
	}
	lit, ok := args[0].(*parser.StringNode)
	return ok && lit.Unescaped.Value != "" && strings.Trim(lit.Unescaped.Value, "mMu0123456789* ") == ""
}

// feeds says what goes where of the calls that make a Hash or a Set of what they are given, once every edge is known.
func (r *encReach) feeds() {
	s, b := r.s, r.s.bin
	flow := func(from []int, to int) {
		for _, p := range from {
			b.maybe = append(b.maybe, sfEdge{from: p, to: to})
		}
	}
	for _, c := range b.calls {
		if len(c.user) > 0 {
			continue
		}
		name := c.n.Name
		isSet := isTopConst(c.n.Receiver, "Set")
		out := b.vals[c.key]
		for _, o := range out {
			switch {
			case name == "to_h" || name == "[]" && isTopConst(c.n.Receiver, "Hash"):
				flow(r.pairKeys(r.grouped(c)), s.keyOf(o))
			case name == "group_by" || name == "tally":
				flow(r.grouped(c), s.keyOf(o))
			case name == "merge":
				flow(slices.Concat(s.keysOf(c.recv), s.keysOf(slices.Concat(c.args...))), s.keyOf(o))
			case name == "zip" || name == "product":
				flow(s.elems(slices.Concat(c.args...)), s.elemOf(s.elemOf(o)))
			case name == "|" || name == "union":
				flow(s.elems(slices.Concat(c.args...)), s.elemOf(o))
			case name == "to_set":
				flow(s.elems(c.recv), s.elemOf(o))
			case isSet && name == "new":
				flow(s.elems(c.arg(0)), s.elemOf(o))
			case isSet && name == "[]":
				flow(slices.Concat(c.args...), s.elemOf(o))
			}
		}
		for _, p := range c.recv {
			switch name {
			case "merge!", "update":
				flow(s.keysOf(slices.Concat(c.args...)), s.keyOf(p))
			case "add", "add?":
				flow(slices.Concat(c.args...), s.elemOf(p))
			}
		}
	}
	for _, x := range b.sites {
		if x.hash { // `h[k] ||= v`
			for _, p := range x.mine {
				flow(x.its, s.keyOf(p))
			}
		}
	}
}

func (r *encReach) settled(places []int) string {
	return r.s.encOf(r.encs, places, func(p int) int { return p })
}

// fromNew: a String.new gets to one of places.
func (r *encReach) fromNew(places []int) bool {
	seen := map[int]bool{}
	r.sources(places, seen)
	for p := range seen {
		if c, ok := r.s.places[p].node.(*parser.CallNode); ok && isStringNew(c) {
			return true
		}
	}
	return false
}

// sources adds places, and every place whose String gets to one of them, to seen.
func (r *encReach) sources(places []int, seen map[int]bool) {
	todo := slices.Clone(places)
	for len(todo) > 0 {
		p := r.s.find(todo[len(todo)-1])
		todo = todo[:len(todo)-1]
		if !seen[p] {
			seen[p] = true
			todo = append(todo, r.in[p]...)
		}
	}
}

func (s *strFlow) keysOf(of []int) []int {
	out := make([]int, 0, len(of))
	for _, p := range of {
		out = append(out, s.keyOf(p))
	}
	return out
}

// grouped is the places of what a call groups by: the block's value, else each element.
func (r *encReach) grouped(c *sfCall) []int {
	s := r.s
	if isTopConst(c.n.Receiver, "Hash") {
		return s.elems(c.arg(0))
	}
	blk, ok := c.n.Block.(*parser.BlockNode)
	if !ok {
		if c.n.Block != nil && symbolArg(c.n.Block) != "itself" {
			return nil
		}
		return s.elems(c.recv)
	}
	body, ok := blk.Body.(*parser.StatementsNode)
	if !ok || len(body.Body) == 0 {
		return nil
	}
	return s.bin.vals[s.bin.keyIn(c, body.Body[len(body.Body)-1])]
}

// pairKeys is the first element of each pair at places: of the literal `[k, v]`s that get there, else any part.
func (r *encReach) pairKeys(places []int) []int {
	s := r.s
	var out []int
	seen := map[int]bool{}
	todo := slices.Clone(places)
	for len(todo) > 0 {
		p := s.find(todo[len(todo)-1])
		todo = todo[:len(todo)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		if arr, ok := s.places[p].node.(*parser.ArrayNode); ok && s.places[p].kind == sfAnon {
			if len(arr.Elements) > 0 {
				k := strKeyOf(s.places[p].file, arr.Elements[0])
				for at, places := range s.bin.vals {
					if at.file == k.file && at.off == k.off && at.len == k.len {
						out = append(out, places...)
					}
				}
			}
			continue
		}
		todo = append(todo, r.in[p]...)
	}
	if out == nil {
		return s.elems(places)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// of is the encodings at places: the one the walk settled, else all that may get there.
func (r *encReach) of(places []int) encSet {
	out := encSet{}
	for _, p := range places {
		p = r.s.find(p)
		if enc := r.encs[p]; enc != "" && r.at[p][enc] {
			out[enc] = true
			continue
		}
		out.add(r.at[p])
	}
	return out
}

// held is the encodings of what the containers at places hold, two deep.
func (r *encReach) held(places []int) encSet {
	out := encSet{}
	var walk func(p, depth int)
	walk = func(p, depth int) {
		for _, q := range []int{r.s.places[r.s.find(p)].elem, r.s.places[r.s.find(p)].key} {
			if q != 0 {
				out.add(r.of([]int{q}))
				if depth < 2 {
					walk(q, depth+1)
				}
			}
		}
	}
	for _, p := range places {
		walk(p, 0)
	}
	return out
}

func (r *encReach) all(places []int) encSet {
	out := r.of(places)
	out.add(r.held(places))
	return out
}

// sides is what a call compares: the encodings on its receiver's side and its arguments'; its is nil where it compares
// the receiver's own parts with each other.
func (r *encReach) sides(c *sfCall) (mine, its encSet) {
	s, name := r.s, c.n.Name
	args := slices.Concat(c.args...)
	if isTopConst(c.n.Receiver, "Hash") && name == "[]" {
		return r.of(r.pairKeys(r.grouped(c))), nil
	}
	if isTopConst(c.n.Receiver, "Set") && (name == "new" || name == "[]") {
		if name == "new" {
			return r.held(args), nil
		}
		return r.of(args), nil
	}
	switch {
	case (encCompares[name] || encOrders[name]) && len(args) > 0:
		return r.comparedSides(c, args)
	case s.recvIs(c, "String", "Integer", "Float", "Symbol"):
		return nil, nil
	case s.hashRecv(c):
		if m, i, ok := r.hashSides(c, args); ok {
			return m, i
		}
		if !encGroups[name] || c.n.Block == nil {
			return nil, nil
		}
	}
	switch {
	case name == "to_h":
		return r.of(r.pairKeys(r.grouped(c))), nil
	case encGroups[name]:
		return r.all(r.grouped(c)), nil
	case encSetAsks[name] && len(args) > 0:
		return r.held(c.recv), r.held(args)
	case (encElemAsks[name] || name == "<<" && s.recvIs(c, "Set")) && c.n.Block == nil && len(args) > 0:
		return r.held(c.recv), r.all(args)
	case encKeyAsks[name] && len(c.args) > 0: // a receiver whose class is not known
		return r.of(s.keysOf(c.recv)), r.of(c.args[0])
	}
	return nil, nil
}

// symbolized is x of `x.to_sym`, else nil.
func symbolized(n parser.Node) parser.Node {
	if c, ok := n.(*parser.CallNode); ok && (c.Name == "to_sym" || c.Name == "intern") {
		return c.Receiver
	}
	return nil
}

// comparedSides is sides for `==` and the like.
func (r *encReach) comparedSides(c *sfCall, args []int) (mine, its encSet) {
	s := r.s
	x, y := hashedBy(c.n.Receiver), hashedBy(firstArg(c.raw))
	if x == nil || y == nil {
		x, y = symbolized(c.n.Receiver), symbolized(firstArg(c.raw))
	}
	if x != nil && y != nil {
		return r.all(s.bin.vals[s.bin.keyIn(c, x)]), r.all(s.bin.vals[s.bin.keyIn(c, y)])
	}
	if k := s.c.classes[s.c.binNote.recv[strKeyOf(c.file, c.n)]]; k != nil && s.programClass(k.RubyName) {
		if s.isRecord(k) { // a Struct's members
			return r.of(s.bin.stored), nil
		}
		return nil, nil
	}
	return r.all(c.recv), r.all(args)
}

// hashSides is sides for a Hash, false for a method that asks no key and no value.
func (r *encReach) hashSides(c *sfCall, args []int) (mine, its encSet, ok bool) {
	s, name := r.s, c.n.Name
	keys := r.of(s.keysOf(c.recv))
	switch {
	case encKeyAsks[name] && len(c.args) > 0:
		return keys, r.all(c.args[0]), true
	case encKeysAsks[name]:
		return keys, r.of(args), true
	case encMergeAsks[name]:
		return keys, r.of(s.keysOf(args)), true
	case encValueAsks[name]:
		return r.of(s.elems(c.recv)), r.of(args), true
	case encRehashAsks[name]:
		return r.of(s.elems(c.recv)), nil, true
	}
	return nil, nil, false
}

// isRecord: k is a Struct or a Data, whose == asks its members.
func (s *strFlow) isRecord(k *Class) bool {
	return slices.ContainsFunc(k.ancestors(), func(a *Class) bool { return a.RubyName == "Struct" || a.RubyName == "Data" })
}

// encAsksOf finds the comparisons of Strings that may be in two encodings.
func (s *strFlow) encAsksOf(r *encReach) *encAsks {
	out := &encAsks{warn: map[strKey]string{}, asked: map[strKey]bool{}}
	ask := func(f *File, key strKey, n parser.Node, op string, mine, its encSet, alone bool) {
		both := encSet{}
		both.add(mine)
		both.add(its)
		if !both.mixed() || !alone && (len(mine) == 0 || len(its) == 0) || s.c.gemFile(f) {
			return
		}
		names := slices.Sorted(maps.Keys(both)) // ASCII-8BIT, the common one, sorts first
		out.warn[key] = fmt.Sprintf("%s: `%s` may compare a String in %s with one in %s: `%s` takes two of the same bytes for one, where Ruby does only when they are ASCII (decision 657)",
			srcPos{f, f.shownLine(n.GetLocation().StartOffset)}, s.text(n), names[0], strings.Join(names[1:], " or "), op)
	}
	for _, c := range s.bin.calls {
		if len(c.user) > 0 && !encCompares[c.n.Name] {
			continue
		}
		mine, its := r.sides(c)
		ask(c.file, c.key, c.n, c.n.Name, mine, its, its == nil)
	}
	for _, c := range s.bin.calls {
		if c.n.Name == "encoding" && len(c.recv) > 0 && !r.of(c.recv)[encBinary] && r.settled(c.recv) == "" && r.fromNew(c.recv) {
			out.warn[c.key] = fmt.Sprintf("%s: `%s` is binary in Ruby until text is appended to it, as String.new makes it: here it is said to be in the encoding its bytes look like (decision 657)",
				srcPos{c.file, c.file.shownLine(c.n.Location.StartOffset)}, s.text(c.n.Receiver))
		}
	}
	for _, x := range s.bin.sites {
		mine, its := r.all(x.mine), r.all(x.its)
		if x.hash {
			mine = r.of(s.keysOf(x.mine))
		}
		if x.text {
			its[encUTF8] = true
		}
		ask(x.file, x.key, x.n, x.op, mine, its, x.alone)
	}
	return out
}

// site notes a comparison that is not a call.
func (b *binWalk) site(s *strFlow, x encSite) {
	x.file, x.key = s.file, b.key(s, x.n)
	b.sites = append(b.sites, x)
}

// pattern notes `case v in p`: p's Strings are compared with v or its parts.
func (b *binWalk) pattern(s *strFlow, at, v, p parser.Node) {
	x := encSite{n: at, op: "in", mine: b.of(s, v)}
	walkNode(p, func(n parser.Node) (bool, bool) {
		switch n := n.(type) {
		case *parser.StringNode:
			x.text = x.text || !isASCII(n.Unescaped.Value) && s.file.utf8Literals()
		case *parser.PinnedVariableNode:
			x.its = append(x.its, b.of(s, n.Variable)...)
		case *parser.PinnedExpressionNode:
			x.its = append(x.its, b.of(s, n.Expression)...)
		case *parser.ConstantReadNode:
			x.its = append(x.its, b.of(s, n)...)
		}
		return false, true
	})
	b.site(s, x)
}
