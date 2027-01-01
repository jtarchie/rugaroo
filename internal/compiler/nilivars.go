package compiler

// nilIvars are the gem ivars of a type the graph sees a write store nil in. Discovery may miss it where the nil comes
// back from a method it types later: parser's `@cs = (pop_literal)`, an Integer in every other write.
func (g *typeGraph) nilIvars() map[string]bool {
	var out map[string]bool
	for _, cls := range g.c.classList {
		if cls.File == nil || !g.c.gemFile(cls.File) {
			continue
		}
		for _, iv := range cls.IvarList {
			if iv.Owner != cls {
				continue
			}
			o, ok := g.read(ivarSlot(cls, iv.Name)).(TOpt)
			if !ok || isAny(o.Elem) || holdsUnknown(o.Elem) || !typeEq(stripOpt(iv.Type), o.Elem) {
				continue
			}
			if out == nil {
				out = map[string]bool{}
			}
			out[cls.Name+iv.Name] = true
		}
	}
	return out
}

// widenNilIvars makes them, and the accessors declared over them, hold nil where the type they have cannot.
func (c *Compiler) widenNilIvars() {
	if c.infer == nil || len(c.infer.NilIvars) == 0 {
		return
	}
	for _, cls := range c.classList {
		for _, iv := range cls.IvarList {
			if iv.Owner == cls && c.infer.NilIvars[cls.Name+iv.Name] && !isOpt(iv.Type) && !isAny(iv.Type) && !isNil(iv.Type) && !leafOpt(TOpt{Elem: iv.Type}) {
				was := iv.Type
				iv.Type = TOpt{Elem: was}
				c.widenAttrs(iv, was)
			}
		}
	}
}
