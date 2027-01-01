package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/boot"
)

// runSite is a `Class.new(k)` of a class held in a value, and the classes compiled for it: one per parent boot saw k be,
// each including the modules that class ended with (Sequel's `Class.new(@dataset_class)`, decision 616).
type runSite struct {
	classes []*Class
	refused string // a parent boot saw get different modules at this site: the call cannot tell which class it makes
}

// allocateName is a run-time class's own allocate, and allocateCall what its body calls.
const (
	allocateName = "allocate"
	allocateCall = "__rugaroo_allocate"
)

// collectRunClasses declares the classes of every Class.new site boot recorded whose superclass is not a constant.
func (c *Compiler) collectRunClasses(rows []boot.RunClassInfo) {
	if len(rows) == 0 {
		return
	}
	calls := map[boot.Loc]*parser.CallNode{}
	files := map[*parser.CallNode]*File{}
	for _, f := range c.parsed {
		if !c.gemFile(f) {
			continue
		}
		anyNode(f.Root, func(n parser.Node) bool {
			if call, isModule := anonClassCall(n); call != nil && !isModule && len(callArgs(call)) == 1 && call.Block == nil {
				if _, failed := c.anonErrors[call]; !failed {
					return false // a constant superclass: decision 145's one class
				}
				calls[f.bootLoc(call.Location.StartOffset)] = call
				files[call] = f
			}
			return false
		})
	}
	kinds := map[string]*Class{}
	parents := map[string]bool{}
	for _, r := range rows {
		at, _ := boot.ParseLoc(r.Site)
		call := calls[boot.Loc{File: realPath(at.File), Line: at.Line}]
		sup := c.classes[r.Parent]
		if r.ParentKey != "" {
			sup = kinds[r.ParentKey]
		}
		if call == nil || sup == nil {
			continue
		}
		if c.runSites == nil {
			c.runSites = map[*parser.CallNode]*runSite{}
		}
		site := c.runSites[call]
		if site == nil {
			site = &runSite{}
			c.runSites[call] = site
			delete(c.anonErrors, call)
		}
		if key := r.Site + "<" + sup.RubyName; parents[key] {
			site.refused = sup.RubyName
			continue
		} else {
			parents[key] = true
		}
		cls := c.declareRunClass(files[call], call, r, sup)
		kinds[r.Key] = cls
		site.classes = append(site.classes, cls)
	}
}

func (c *Compiler) declareRunClass(f *File, call *parser.CallNode, r boot.RunClassInfo, sup *Class) *Class {
	h := fnv.New32a()
	_, _ = h.Write([]byte(sup.RubyName + "+" + strings.Join(r.Modules, ",")))
	line := f.line(call.Location.StartOffset)
	cls := c.declareHidden(f, fmt.Sprintf("%s_%08x", c.anonName(f, call), h.Sum32()), line, false)
	cls.Display = fmt.Sprintf("#<Class:%s:%d>", f.Name, line)
	cls.superRef = &constRef{node: &parser.ConstantReadNode{Name: sup.RubyName, Location: call.Location}, file: f}
	if strings.Contains(sup.RubyName, "::") {
		cls.superRef.node = constPathNode(sup.RubyName, parser.Location{})
	}
	cls.isPerRun, cls.isRunClass = true, true
	for _, m := range r.Modules {
		if c.classes[m] != nil && !c.staticallyIncludes(sup, c.classes[m]) {
			cls.Includes = append(cls.Includes, Include{ref: constRef{node: constPathNode(m, parser.Location{}), file: f}, srcPos: srcPos{f, line}, latent: true})
		}
	}
	loc := call.Location
	def := &parser.DefNode{Name: allocateName, Receiver: &parser.SelfNode{Location: loc}, Location: loc, NameLoc: loc,
		Body: &parser.StatementsNode{Location: loc, Body: []parser.Node{&parser.CallNode{Name: allocateCall, Location: loc}}}}
	cls.singletonDefs = append(cls.singletonDefs, singletonDef{node: def, file: f})
	return cls
}

// genClassLiteral is a Class.new or Module.new call the compiler declared a class for.
func (f *fctx) genClassLiteral(n *parser.CallNode, expected Type) (expr, bool) {
	if site := f.c.runSites[n]; site != nil {
		return f.genRunClass(n, site), true
	}
	if cls := f.c.anonClasses[n]; cls != nil {
		if cls.superRef != nil && f.c.superMissing(cls) {
			return f.genConstRead(cls.superRef.node), true
		}
		return f.genAnonClass(n, cls, expected), true
	}
	return expr{}, false
}

// genRunClass evaluates a run-time Class.new(k): a fresh class object of the class compiled for what k is, its parent's
// inherited told of it. Any other k raises, as no class was compiled for it.
func (f *fctx) genRunClass(n *parser.CallNode, site *runSite) expr {
	arg := callArgs(n)[0]
	sup, res := f.newTmp(), f.newTmp()
	f.define(goExpr(sup), goCall("any", "", f.coerce(arg, f.genExpr(arg, nil), TAny{})))
	f.varDecl(res, "any", nil)
	for _, cls := range site.classes {
		if site.refused == cls.Super.RubyName {
			continue
		}
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("_"), ast.NewIdent("ok_")}, Tok: token.DEFINE,
			Rhs: []ast.Expr{&ast.TypeAssertExpr{X: goExpr(sup), Type: goExpr("*" + cls.Super.meta.Name)}}}, ast.NewIdent("ok_"))
		f.assignTo(goExpr(res), xOf(f.genPerRunClass(n, cls)))
		f.closeBlock()
	}
	f.openIf(nil, goExpr(res+" == nil"))
	f.emitStmt(&ast.ExprStmt{X: goCall("panic", "", goCall("rbNoRunClass", "", goExpr(sup), strLit(fmt.Sprintf("%s:%d", f.f.Name, f.f.line(n.Location.StartOffset)))))})
	f.closeBlock()
	return expr{x: goExpr(res), typ: TAny{}}
}

// genRunAllocate is the body of a run-time class's allocate: an object of the class object it is called on, without
// initialize; an ivar that would not read nil unset is refused, as genAllocate's.
func (f *fctx) genRunAllocate(n *parser.CallNode) expr {
	cls := f.owner.metaOf
	f.checkAllocates(n, cls)
	return expr{x: goCall("New"+cls.Name+"Blank", "", &ast.TypeAssertExpr{X: goExpr(f.selfCode), Type: goExpr("*" + cls.meta.Name)}), typ: TClass{C: cls}}
}

// perRunClasses are the classes a Class.new call makes a fresh class object of each time it runs.
func (c *Compiler) perRunClasses(n *parser.CallNode) []*Class {
	if site := c.runSites[n]; site != nil {
		return site.classes
	}
	if cls := c.anonClasses[n]; cls != nil && cls.isPerRun {
		return []*Class{cls}
	}
	return nil
}

// runReady is the check a run-time class's constructors begin with: its include calls have run.
func (c *Compiler) runReady(cls *Class) []ast.Stmt {
	if !cls.isRunClass || !slices.ContainsFunc(cls.Includes, func(inc Include) bool { return inc.latent }) {
		return nil
	}
	return []ast.Stmt{&ast.ExprStmt{X: goCall("rbRunClassReady", "", ast.NewIdent("k"))}}
}
