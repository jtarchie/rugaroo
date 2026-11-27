package compiler

import (
	"fmt"
	"regexp"
	"time"
)

// Crystal re-types only what a changed type reaches; this measures how much of a round that would be at method granularity.

// walkRec keeps positions, not keys, because a changed parameter changes every key under its def.
type walkRec struct {
	reads   map[string]bool
	callees map[string]bool
	ret     string
	retType Type
	retWhy  string
	uses    map[pendingKey][]paramUse
	counted bool
	took    time.Duration
	start   time.Time
	child   time.Duration
}

// walkLog is carried to the next round in inference.walks, so that round can tell which walks it repeats.
type walkLog struct {
	recs  map[string]*walkRec
	stack []*walkRec
	bufs  map[*Method]map[pendingKey][]paramUse
}

var keyPos = regexp.MustCompile(`^(.*?:\d+:\d+:)`)

// pendingPos groups a def's, lambda's or block's keys, which all start with its position.
func pendingPos(k pendingKey) string {
	if m := keyPos.FindStringSubmatch(string(k)); m != nil {
		return m[1]
	}
	return string(k)
}

// walkKey survives rounds, where *Method does not: each round is a fresh compile.
func walkKey(m *Method) string {
	if m.Node == nil || m.File == nil {
		return ""
	}
	owner := ""
	if m.Owner != nil {
		owner = m.Owner.Name
	}
	return m.File.posKey(m.Node.Location.StartOffset) + owner + "#" + m.Name
}

// methodPos is what a caller depends on when it reads m's signature.
func methodPos(m *Method) string {
	if m.Node == nil || m.File == nil {
		return ""
	}
	return m.File.posKey(m.Node.Location.StartOffset)
}

// noteRead is called from pendingType, the one place a pending type is read (decision 279).
func (c *Compiler) noteRead(k pendingKey) {
	if c.walks == nil || len(c.walks.stack) == 0 {
		return
	}
	c.walks.stack[len(c.walks.stack)-1].reads[pendingPos(k)] = true
}

// noteCallee: a caller reads both m's signature and its inferred return.
func (c *Compiler) noteCallee(m *Method) {
	if c.walks == nil || len(c.walks.stack) == 0 || m == nil {
		return
	}
	top := c.walks.stack[len(c.walks.stack)-1]
	if k := walkKey(m); k != "" {
		top.callees[k] = true
	}
	if p := methodPos(m); p != "" {
		top.reads[p] = true
	}
	if m.Owner != nil {
		top.reads[classPos(m.Owner)] = true
	}
	for _, k := range sigKeys(m) { // a stored block's keys sit at the &block parameter, not the def
		top.reads[pendingPos(k)] = true
	}
}

// sigKeys are the pending keys m's signature is typed from, wherever their positions are.
func sigKeys(m *Method) []pendingKey {
	var out []pendingKey
	for _, p := range m.Params {
		if p.Pending != "" {
			out = append(out, p.Pending)
		}
	}
	if b := m.Block; b != nil {
		if b.Src != "" {
			out = append(out, pendingKey(b.Src))
		}
		if b.SelfPending != "" {
			out = append(out, b.SelfPending)
		}
	}
	return out
}

// beginWalk times a walk without its callees', which run nested inside it.
func (c *Compiler) beginWalk(m *Method) func() {
	if c.walks == nil {
		return func() {}
	}
	c.noteCallee(m)
	r := &walkRec{reads: map[string]bool{}, callees: map[string]bool{}, start: time.Now()}
	if p := methodPos(m); p != "" {
		r.reads[p] = true
	}
	if m.Owner != nil {
		r.reads[classPos(m.Owner)] = true
	}
	for _, k := range sigKeys(m) {
		r.reads[pendingPos(k)] = true
	}
	c.walks.stack = append(c.walks.stack, r)
	return func() {
		c.walks.stack = c.walks.stack[:len(c.walks.stack)-1]
		elapsed := time.Since(r.start)
		r.took = elapsed - r.child
		if n := len(c.walks.stack); n > 0 {
			c.walks.stack[n-1].child += elapsed
		}
		if m.Ret != nil {
			r.ret, r.retType, r.retWhy = fmt.Sprint(m.Ret), m.Ret, m.retWhy
		}
		r.counted, r.uses = c.retWalked[m], c.walks.bufs[m]
		if k := walkKey(m); k != "" {
			c.walks.recs[k] = r
		}
	}
}

// classPos is the position a walk depends on by being, or calling, a method of cls.
func classPos(cls *Class) string { return "class:" + cls.Name }
