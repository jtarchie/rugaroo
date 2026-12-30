package compiler

import (
	"encoding/json"
	"slices"
	"strings"
)

// API is what a library's user files offer other code: their public classes, methods, top-level defs and constants, by the
// names the generated Go gives them (decision 597). The types are the Go declarations' own.
type API struct {
	Classes []APIClass  `json:"classes"`
	Defs    []APIMethod `json:"defs"`
	Consts  []APIName   `json:"consts"`
}

// APIName is a Ruby name and its Go one.
type APIName struct {
	Ruby string `json:"ruby"`
	Go   string `json:"go"`
}

// APIClass is a class or module.
type APIClass struct {
	APIName
	Super   string      `json:"super"` // the user class it inherits from, by Go name
	Module  bool        `json:"module"`
	Value   bool        `json:"value,omitempty"` // a Go value struct: its type is C, not *C (decision 441)
	New     *APIMethod  `json:"new"`             // nil for a module, or a private new
	Methods []APIMethod `json:"methods"`
}

// APIMethod is a public method. Go is a function taking the receiver first, or, when Direct, a method.
type APIMethod struct {
	APIName
	Direct bool   `json:"direct,omitempty"`
	Static bool   `json:"static,omitempty"` // def self.x
	Attr   bool   `json:"attr,omitempty"`   // an attr_* accessor: it cannot raise
	Iter   bool   `json:"iter,omitempty"`   // yields only: returns a Go iterator
	Skip   string `json:"skip,omitempty"`   // why a Go caller cannot have it
}

const apiMark = "\n// rugaroo:api "

// append adds the list to the program's code; neither a program that is no library nor one that failed to format has any.
func (a *API) append(code []byte) []byte {
	if a == nil || code == nil {
		return code
	}
	b, err := json.Marshal(a)
	if err != nil {
		panic(err) // strings and bools only
	}
	return slices.Concat(code, []byte(apiMark), b, []byte("\n"))
}

// libraryAPI lists the user files' public API and the names the pruner must keep for it: nothing in the program calls most.
// Both are nil unless this compile is a library's.
func (c *Compiler) libraryAPI() (*API, []string) {
	if !c.env.Library {
		return nil, nil
	}
	api := &API{}
	roots := []string{"rbLibCatch", "rbLibError", "rbLibSlice", "rbLibArray", "rbLibMap", "rbLibHash", "rbLibObjHash", "rbLibNew", "rbLibOptObj", "rbLibObjOpt", "rbLibOpt", "rbLibSome", "rbLibPtr", "rbLibDeref", "rbLibRef", "rbLibAny", "rbLibGo"}
	for _, cls := range c.classList {
		if !c.libraryFile(cls.File) || cls.metaOf != nil || cls.hidden || cls.isTemplate() || cls.isPerRun || len(cls.TypeParams) > 0 || strings.Contains(cls.RubyName, "#") {
			continue
		}
		a, names := c.apiClass(cls)
		roots = append(roots, names...)
		api.Classes = append(api.Classes, a)
	}
	for _, m := range c.topDefList {
		if c.libraryFile(m.File) && m.Node != nil {
			api.Defs = append(api.Defs, APIMethod{APIName: APIName{m.Name, m.GoName}, Iter: m.Iterator, Skip: apiSkip(m)})
			roots = append(roots, m.GoName)
		}
	}
	for _, k := range c.constList {
		if c.libraryFile(k.File) && k.RubyName != "" && k.RubyName[0] >= 'A' && k.RubyName[0] <= 'Z' && !k.inMethod {
			api.Consts = append(api.Consts, APIName{k.RubyName, k.GoName})
			roots = append(roots, k.GoName)
		}
	}
	return api, roots
}

func (c *Compiler) libraryFile(f *File) bool { return f != nil && !f.isPrelude() && !c.gemFile(f) }

// apiClass is a class's part of the API and the names to keep for it.
func (c *Compiler) apiClass(cls *Class) (APIClass, []string) {
	var roots []string
	a := APIClass{APIName: APIName{cls.RubyName, cls.Name}, Module: cls.IsModule, Value: cls.byValue}
	if s := cls.Super; s != nil && c.libraryFile(s.File) {
		a.Super = s.Name
	}
	if !cls.IsModule && cls.isStruct() {
		roots = append(roots, cls.Name, cls.ctorName())
		if !cls.privateNew {
			n := APIMethod{APIName: APIName{"new", cls.ctorName()}}
			if init := cls.lookup("initialize"); init != nil {
				n.Skip = apiSkip(init.M)
			}
			a.New = &n
		}
	}
	if !cls.IsModule { // a module's instance methods reach Go through the classes that include it
		for _, m := range cls.MethodList {
			if am, ok := c.apiMethod(cls, m); ok {
				a.Methods = append(a.Methods, am)
			}
		}
	}
	if cls.meta != nil {
		for _, m := range cls.meta.MethodList {
			if am, ok := c.apiMethod(cls.meta, m); ok {
				am.Static = true
				a.Methods = append(a.Methods, am)
			}
		}
		roots = append(roots, classVar(cls))
	}
	for _, m := range a.Methods {
		roots = append(roots, m.Go)
	}
	return a, roots
}

func (c *Compiler) apiMethod(cls *Class, m *Method) (APIMethod, bool) {
	if m.Private || m.Protected || m.File == nil || m.File.isPrelude() || m.Kind == kindSynth || m.Name == "initialize" || strings.HasPrefix(m.Name, "_") {
		return APIMethod{}, false
	}
	am := APIMethod{APIName: APIName{m.Name, freeFuncName(m)}, Iter: m.Iterator, Skip: apiSkip(m)}
	am.Attr = m.Kind == kindAttrReader || m.Kind == kindAttrWriter
	if am.Attr || c.isDirectMethod(m) {
		am.Go, am.Direct = m.GoName, true
	} else if len(c.sendArms(cls, m)) > 0 { // a subclass defines it again: the call must ask the object
		if c.dispatchable(cls, m) {
			am.Go = c.registerSend(&entry{Owner: cls, M: m})
		} else {
			am.Go, am.Direct = m.GoName, true // the class's interface declares it
		}
	}
	return am, true
}

// apiSkip is why a method has no Go wrapper: its Go signature is not the Ruby one's.
func apiSkip(m *Method) string {
	switch {
	case m.generic():
		return "it is generic"
	case m.calleeDefaults:
		return "its defaults are computed when it is called"
	case slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest || p.KwRest }):
		return "it takes any number of arguments"
	case slices.ContainsFunc(m.Params, func(p Param) bool { return p.Out }):
		return "it changes a String argument in place"
	case m.Block != nil && m.Block.Optional:
		return "its block is optional"
	}
	return ""
}
