package compiler

import (
	"fmt"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// RUGAROO_DYN_COUNT is a measurement build: the site key matches RUGAROO_UNTYPED_REPORT's site lines so the two join, and nothing is emitted when unset.

// ponytail: plain `rbDyn_hits[id]++` loses increments when goroutines race on a site; atomic adds if a threaded program needs exact counts (never a lock).
func (f *fctx) dynHit(n parser.Node, what, recv string) string {
	c := f.c
	if !c.env.DynCount || f.pass != 2 {
		return recv
	}
	key := f.posOf(n).String() + " " + what
	id, ok := c.dynHitIDs[key]
	if !ok {
		if c.dynHitIDs == nil {
			c.dynHitIDs = map[string]int{}
		}
		id = len(c.dynHitKeys)
		c.dynHitIDs[key] = id
		c.dynHitKeys = append(c.dynHitKeys, key)
	}
	return fmt.Sprintf("rbDyn_hit(%d, %s)", id, recv)
}

// The write at exit rides on rbProfileStop, the one hook rbFinish calls after at_exit, so the prelude stays untouched; a -profile-out build sets it too and the two do not combine.
func (c *Compiler) emitDynHits() {
	c.w("var rbDyn_hits [%d]uint64\n\n", max(len(c.dynHitKeys), 1))
	c.w("func rbDyn_hit(id int, v any) any {\n\trbDyn_hits[id]++\n\treturn v\n}\n\n")
	c.w("var rbDyn_hitSites = [...]string{\n")
	for _, k := range c.dynHitKeys {
		c.w("\t%q,\n", k)
	}
	c.w("}\n\n")
	c.w("var _ = func() bool {\n\trbProfileStop = func() {\n\t\tpath := os.Getenv(\"RUGAROO_DYN_HITS\")\n\t\tif path == \"\" {\n\t\t\treturn\n\t\t}\n")
	c.w("\t\tvar b []byte\n\t\tfor id, site := range rbDyn_hitSites {\n\t\t\tif n := rbDyn_hits[id]; n > 0 {\n")
	c.w("\t\t\t\tb = strconv.AppendInt(b, int64(id), 10)\n\t\t\t\tb = append(b, ' ')\n\t\t\t\tb = strconv.AppendUint(b, n, 10)\n\t\t\t\tb = append(b, ' ')\n\t\t\t\tb = append(b, site...)\n\t\t\t\tb = append(b, '\\n')\n")
	c.w("\t\t\t}\n\t\t}\n\t\t_ = os.WriteFile(path, b, 0o644)\n\t}\n\treturn true\n}()\n\n")
}

// kwShape is a dynamic call's keyword shape for its RUGAROO_DYN_COUNT key: " kw=N" for N literal keywords, " kwsplat" when a **h is among them, "" for none.
func kwShape(args []parser.Node) string {
	for _, a := range args {
		kh, ok := a.(*parser.KeywordHashNode)
		if !ok {
			continue
		}
		for _, el := range kh.Elements {
			if _, sp := el.(*parser.AssocSplatNode); sp {
				return " kwsplat"
			}
		}
		return fmt.Sprintf(" kw=%d", len(kh.Elements))
	}
	return ""
}
