package boot

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A value boot captured can be one Ruby makes anew each run: a random secret, the time, the process id. It must not be
// compiled in: every run of the program, and every copy of it, would share it. What differs between two boots is such a
// value, however it was derived; it is named here by where it is in the manifest and taken out (decision 626).

// Unstable is one value of a manifest that another boot captured differently.
type Unstable struct {
	Kind  string `json:"kind"`            // one of the constants below
	Index int    `json:"index"`           // in DefineMethods, Evals or Structs[Owner]
	Owner string `json:"owner,omitempty"` // UnstableDefault: the struct
	Name  string `json:"name,omitempty"`  // UnstableCapture: the local; UnstableEval: the def, or "" for code outside one
	Class string `json:"class,omitempty"` // UnstableCapture: the value's class when both boots agree on it
}

// The kinds of Unstable.
const (
	UnstableCapture = "capture"
	UnstableEval    = "eval"
	UnstableConst   = "const" // a const_set's value, in Evals
	UnstableDefault = "default"
	UnstableBranch  = "branch" // an if/unless/case that took another arm: Name is where it is, as "path:line:col"
)

// unstableLit stands for an unstable value where its Ruby literal was. It is no Ruby, so one that slips through cannot compile.
const unstableLit = "\x00unstable:"

// UnstableLit is what Mask writes for a value of class cls ("" when not known).
func UnstableLit(cls string) string { return unstableLit + cls }

// IsUnstable reads UnstableLit's text back.
func IsUnstable(lit string) (cls string, ok bool) { return strings.CutPrefix(lit, unstableLit) }

// checkEnv has boot_hook.rb move the clock, so that a captured date or whole second differs too.
const checkEnv = "RUGAROO_BOOT_CHECK=1"

// checked reports whether m holds any value another boot could have captured differently.
func (m *Manifest) checked() bool {
	return len(m.DefineMethods) > 0 || len(m.Evals) > 0 || len(m.Structs) > 0 || len(m.Branches) > 0
}

// FindUnstable boots again, as Capture did for m, and lists what the two captured differently. defs names the defs
// in one eval's source whose text the other's does not have ("" for a difference outside every def).
func (m *Manifest) FindUnstable(ctx context.Context, defs func(a, b string) []string) ([]Unstable, error) {
	if m.again == nil || !m.checked() {
		return nil, nil
	}
	again, err := m.again(ctx, checkEnv)
	if err != nil { // a boot the moved clock breaks (a certificate that expires) may still run on the real one
		again, err = m.again(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("the load phase ran once but not a second time, which rugaroo needs to tell the values Ruby makes anew each run (decision 626): %w", err)
	}
	return m.unstable(again, defs), nil
}

func (m *Manifest) unstable(again *Manifest, defs func(a, b string) []string) []Unstable {
	var out []Unstable
	methods := twins(m.DefineMethods, again.DefineMethods, func(d MethodInfo) string {
		return fmt.Sprintf("%s %v %s %s %s", d.Owner, d.Singleton, d.Name, d.Loc, d.Block)
	})
	for i, d := range m.DefineMethods {
		for _, name := range sortedKeys(d.Captures) {
			lit, other := d.Captures[name], ""
			if methods[i] != nil {
				other = methods[i].Captures[name]
			}
			if lit == other {
				continue
			}
			cls := litClass(lit)
			if litClass(other) != cls {
				cls = ""
			}
			out = append(out, Unstable{Kind: UnstableCapture, Index: i, Name: name, Class: cls})
		}
	}
	evals := twins(m.Evals, again.Evals, func(e EvalInfo) string {
		name := ""
		if e.Kind == "const_set" {
			name, _, _ = strings.Cut(e.Source, " = ")
		}
		return e.Kind + " " + e.Self + " " + e.Caller + " " + name
	})
	for i, e := range m.Evals {
		if e.Kind == "run" || evals[i] != nil && evals[i].Source == e.Source { // the trace's own, which boot never sees and its site compares (decision 374)
			continue
		}
		other := ""
		if evals[i] != nil {
			other = evals[i].Source
		}
		if e.Kind == "const_set" {
			out = append(out, Unstable{Kind: UnstableConst, Index: i})
			continue
		}
		for _, d := range defs(e.Source, other) {
			out = append(out, Unstable{Kind: UnstableEval, Index: i, Name: d})
		}
	}
	for _, owner := range sortedKeys(m.Structs) {
		props := twins(m.Structs[owner], again.Structs[owner], func(p StructProp) string { return p.Name })
		for i, p := range m.Structs[owner] {
			if p.Default != "" && (props[i] == nil || props[i].Default != p.Default) {
				out = append(out, Unstable{Kind: UnstableDefault, Index: i, Owner: owner})
			}
		}
	}
	branches := twins(m.Branches, again.Branches, BranchInfo.at)
	for i, b := range m.Branches {
		if branches[i] != nil && !slices.Equal(b.ran(), branches[i].ran()) {
			out = append(out, Unstable{Kind: UnstableBranch, Name: b.at()})
		}
	}
	return out
}

func (b BranchInfo) at() string { return b.String() + ":" + strconv.Itoa(b.Col) }

// ran is which arms ran at all, not how often.
func (b BranchInfo) ran() []bool {
	out := make([]bool, 0, 2+len(b.Arms))
	out = append(out, b.Then > 0, b.Else > 0)
	for _, a := range b.Arms {
		out = append(out, a.Count > 0)
	}
	return out
}

// bothArms is b as if every arm had run, which the compiler reads as a condition only the run decides (decision 201).
func (b BranchInfo) bothArms() BranchInfo {
	b.Then, b.Else, b.Arms = 1, 1, slices.Clone(b.Arms)
	for i := range b.Arms {
		b.Arms[i].Count = 1
	}
	return b
}

// Mask is m without the values us names; m itself is left as it is. dropDefs takes the named defs' bodies out of an
// eval's source. What names nothing in m (another program's list, from a stale cache entry) is skipped.
func (m *Manifest) Mask(us []Unstable, dropDefs func(src string, names []string) string) *Manifest {
	if m == nil || len(us) == 0 {
		return m
	}
	out := *m
	out.DefineMethods, out.Evals = slices.Clone(m.DefineMethods), slices.Clone(m.Evals)
	structs := make(map[string][]StructProp, len(m.Structs))
	for k, ps := range m.Structs {
		structs[k] = slices.Clone(ps)
	}
	out.Structs = structs
	evalDefs, branches := map[int][]string{}, map[string]bool{}
	cloned := map[int]bool{}
	for _, u := range us {
		switch {
		case u.Kind == UnstableCapture && u.Index < len(out.DefineMethods):
			d := &out.DefineMethods[u.Index]
			if !cloned[u.Index] {
				cloned[u.Index] = true
				caps := make(map[string]string, len(d.Captures))
				for k, v := range d.Captures {
					caps[k] = v
				}
				d.Captures = caps
			}
			d.Captures[u.Name] = UnstableLit(u.Class)
		case u.Kind == UnstableEval && u.Index < len(out.Evals):
			evalDefs[u.Index] = append(evalDefs[u.Index], u.Name)
		case u.Kind == UnstableBranch:
			branches[u.Name] = true
		case u.Kind == UnstableConst && u.Index < len(out.Evals):
			name, _, _ := strings.Cut(out.Evals[u.Index].Source, " = ")
			out.Evals[u.Index].Source = name + " = " + UnstableLit("") + "\n"
		case u.Kind == UnstableDefault && u.Index < len(structs[u.Owner]):
			structs[u.Owner][u.Index].Default = UnstableLit("")
		}
	}
	if len(branches) > 0 {
		out.Branches = slices.Clone(m.Branches)
		for i, b := range out.Branches {
			if branches[b.at()] {
				out.Branches[i] = b.bothArms()
			}
		}
	}
	for i, names := range evalDefs {
		out.Evals[i].Source = dropDefs(out.Evals[i].Source, names)
	}
	return &out
}

// twins finds each of as its twin among bs: the one with the same key, the nth for the nth. Two boots need not run
// threads in one order. nil has none.
func twins[T any](as, bs []T, key func(T) string) []*T {
	at := func(x T) string { return address.ReplaceAllString(key(x), "0x") }
	byKey := map[string][]*T{}
	for i := range bs {
		byKey[at(bs[i])] = append(byKey[at(bs[i])], &bs[i])
	}
	out := make([]*T, len(as))
	for i, a := range as {
		k := at(a)
		if len(byKey[k]) > 0 {
			out[i], byKey[k] = byKey[k][0], byKey[k][1:]
		}
	}
	return out
}

var address = regexp.MustCompile(`0x[0-9a-f]{8,}`) // an anonymous class's name

// litClass is the class of one of boot_hook.rb's literals, for those a typed cell can hold; "" for the rest.
func litClass(lit string) string {
	switch {
	case lit == "":
		return ""
	case lit[0] == '"':
		return "String"
	case lit[0] == ':' && !strings.HasPrefix(lit, "::"):
		return "Symbol"
	}
	_, err := strconv.ParseInt(lit, 10, 64)
	if err == nil {
		return "Integer"
	}
	_, err = strconv.ParseFloat(lit, 64)
	if err == nil && strings.ContainsAny(lit, ".e") {
		return "Float"
	}
	return ""
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
