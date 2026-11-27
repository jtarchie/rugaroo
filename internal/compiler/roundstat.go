package compiler

import (
	"fmt"
	"strings"
)

// roundStats is what one inference round did, for RUGAROO_TIMING's `round work` line and RUGAROO_ROUND_DUMP: the
// measurements docs/research/round-cost-2026-11.md's stages are sized by, and the state a stage must leave as it was.
type roundStats struct {
	dry, dryPass int             // refineIvars' tries (its baseline is not one), and those that passed
	seen         map[*Class]bool // the classes a dry run emitted: those that can see a candidate ivar
	rets         map[*Method]retSnap
	refine       string // the candidates and which were kept
}

type retSnap struct {
	ret      Type
	roundRet bool
}

func (rs *roundStats) try(ok bool) {
	if rs == nil {
		return
	}
	rs.dry++
	if ok {
		rs.dryPass++
	}
}

func (rs *roundStats) sees(cls *Class) {
	if rs != nil {
		rs.seen[cls] = true
	}
}

// accepted is the end of refineIvars: the returns its last try left, and what it kept.
func (rs *roundStats) accepted(c *Compiler, sig []string, kept []bool) {
	if rs == nil {
		return
	}
	rs.rets = map[*Method]retSnap{}
	for _, m := range c.inferredMethods() {
		if m.Ret != nil {
			rs.rets[m] = retSnap{m.Ret, m.roundRet}
		}
	}
	var b strings.Builder
	for i, s := range sig {
		fmt.Fprintf(&b, "refine %s kept=%v\n", s, kept[i])
	}
	rs.refine = b.String()
}
