package compiler

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// linkSupers resolves every superclass and include, and refuses a cycle: what constant lookup and ancestors() need,
// so the mutable-String walk (strFlowRun) runs after it and names classes as Ruby resolves them (decision 584).
func (c *Compiler) linkSupers() {
	for _, cls := range c.classList {
		if sup := c.superclassOf(cls); sup != nil {
			cls.Super = sup
			sup.Subclasses = append(sup.Subclasses, cls)
		}
		for i := range cls.Includes {
			c.linkInclude(cls, &cls.Includes[i])
		}
	}
	c.checkCycles()
	c.markFamilies()
	c.markHeldGo()
}

// markFamilies makes a user or gem subclass of a container (Hash, Array, Set) that has subclasses of its own, and those
// subclasses, ordinary struct classes: self is their interface, so a method of the parent reaches the child's override.
// Only the topmost embeds the container, and what no class of the family defines runs there (decision 614). A subclass
// nothing extends has no override to miss and keeps decision 165's direct calls.
func (c *Compiler) markFamilies() {
	var family []*Class
	for _, cls := range c.classList {
		if cls.File != nil && !cls.File.isPrelude() && (cls.copiesContainer() || cls.hashBase) && (len(cls.Subclasses) > 0 || cls.Super.hashBase) {
			family = append(family, cls)
		}
	}
	for _, cls := range family {
		cls.family, cls.GoType, cls.TypeParams = true, "", nil
	}
}

// addFamilySlots gives a family's topmost class `def m(...) = super` for each container method only a class below it
// overrides (`[]` in a grandchild of Hash): a call on a value typed as the parent then reaches the override, where the
// container's own method would be called directly.
func (c *Compiler) addFamilySlots(ctx context.Context) {
	c.addSetNames(ctx)
	for _, cls := range slices.Clone(c.classList) {
		if !cls.family || cls.embedder() == cls {
			continue
		}
		top := cls.embedder()
		for _, e := range cls.methodSet() {
			pe := top.lookup(e.M.Name)
			if e.Owner == top || e.M.Kind != kindDef || e.M.File == nil || e.M.File.isPrelude() || pe == nil || !top.containerOwned(pe.Owner) || pe.M.Name == "initialize" {
				continue
			}
			params := "*args"
			n := fixedArity(e.M.Node)
			if n < 0 {
				n = fixedArity(pe.M.Node)
			}
			if n >= 0 {
				ps := make([]string, n)
				for i := range ps {
					ps[i] = "a" + strconv.Itoa(i)
				}
				params = strings.Join(ps, ", ")
			}
			if pe.M.Block != nil {
				params = strings.TrimPrefix(params+", &blk", ", ")
			}
			c.addForwarder(ctx, pendingAlias{f: top.File, cls: top, n: e.M.Node, newName: e.M.Name}, "("+params+") = super")
			for _, k := range c.classList {
				k.msetCache, k.msetIndex = nil, nil
			}
		}
	}
}

// addSetNames gives a program's direct subclass of Set its own inspect and to_s, `def inspect = super`, which name the
// class (`#<St: {1}>`): the Set it embeds does not know it (genContainerSuper, decision 632).
func (c *Compiler) addSetNames(ctx context.Context) {
	for _, cls := range slices.Clone(c.classList) {
		if !cls.hashBase || cls.Super == nil || cls.Super.RubyName != "Set" || cls.File == nil || cls.File.isPrelude() {
			continue
		}
		for _, name := range []string{"inspect", "to_s"} {
			if e := cls.lookup(name); e != nil && e.Owner == cls.Super {
				c.addForwarder(ctx, pendingAlias{f: cls.File, cls: cls, n: e.M.Node, newName: name}, " = super")
			}
		}
		cls.msetCache, cls.msetIndex = nil, nil
	}
}

func (c *Compiler) link(ctx context.Context) {
	c.checkInstanceBounds()
	c.checkNumeric()
	c.addPositionalNews(ctx)
	c.buildMetas()
	c.declareLatentIvars()
	c.applyAliasNews(ctx)
	c.checkSpecUses() // before signatures: a bad let name would otherwise surface as an override mismatch
	for _, cls := range c.classList {
		if cls.GoType != "" && cls.Super != nil && cls.Super.isStruct() && !cls.Super.universal {
			c.errorAt(cls.srcPos, "@go_type class %s cannot inherit from struct class %s", cls.Name, cls.Super.Name)
		}
		if cls.isStruct() && !cls.universal && len(cls.TypeParams) > 0 && !cls.isTemplate() && !cls.hashBase {
			c.errorAt(cls.srcPos, "generic struct classes are not supported")
		}
	}
	c.addSigIvars()
	c.inheritRedeclaredReaders()
	c.declareIvarAnnotations()
	c.checkIvarModules()
	c.expandDelegations(ctx)
	c.applyPrepends()
	c.copyIncluderTemplates()
	c.linkAliases(ctx)
	c.linkVisibility()
	c.addFamilySlots(ctx)
	c.separateFreeFuncs()
	c.methodClassVars()
	c.userGlobals()
	c.includeFromEach() // before any override inherits from the module, which needs its type args
	// method signatures
	for _, cls := range c.classList {
		for _, m := range cls.MethodList {
			c.resolveMethod(m)
			nameCmpNil(m)
		}
	}
	for _, m := range c.topDefList {
		c.resolveMethod(m)
	}
	c.strLinkTypes()
	c.markOutParams()
	c.markCalleeDefaults()
	c.markSuperBridges()
	for _, cls := range c.classList {
		for _, m := range cls.MethodList {
			switch {
			case c.overridesIterator(m) || c.blockEachOfEnumerable(cls, m):
				m.seqAdapter = true
				m.GoName += "_blk"
			case c.restEachOfEnumerable(cls, m):
				m.seqRest = true
				m.GoName += "_rest"
			case protoOptShape(m):
				m.protoOpt = true
				m.GoName += "_opt"
			case c.looseShown(m):
				m.shownAny = true
				m.GoName += looseShownSuffix
			}
		}
	}
	c.publicGemOverrides()
	for _, cls := range c.classList {
		c.linkOverrides(cls)
	}
	for _, cls := range c.classList {
		ms := make([]*Method, 0, len(cls.MethodList))
		for _, e := range cls.methodSet() {
			ms = append(ms, e.M)
		}
		c.checkGoNames(cls.RubyName, ms)
	}
	c.checkGoNames("the top level", c.topDefList)
}
