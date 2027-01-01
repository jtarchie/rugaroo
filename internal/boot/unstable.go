package boot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A value boot captured can be one Ruby makes anew each run: a random secret, the time, the process id. It must not be
// compiled in: every run of the program, and every copy of it, would share it. What differs between two boots is such a
// value, however it was derived; it is named here by where it is in the manifest and taken out (decision 626).

// Unstable is one value of a manifest that another boot captured differently, or that the environment decides.
type Unstable struct {
	Kind  string    `json:"kind"`             // one of the constants below
	Index int       `json:"index"`            // in DefineMethods, Evals or Structs[Owner]
	Owner string    `json:"owner,omitempty"`  // UnstableDefault: the struct
	Name  string    `json:"name,omitempty"`   // UnstableCapture: the local; UnstableEval: the def, or "" for code outside one
	Class string    `json:"class,omitempty"`  // UnstableCapture: the value's class when both boots agree on it
	Env   []EnvRead `json:"env,omitempty"`    // the environment variables it comes from, as far as boot can tell (decision 628)
	Soft  bool      `json:"soft,omitempty"`   // both boots agree, but its line read Env: computed at start where that is possible, else boot's
	ByEnv bool      `json:"by_env,omitempty"` // UnstableBranch: the boot it differs in had another environment
}

// The kinds of Unstable.
const (
	UnstableCapture = "capture"
	UnstableEval    = "eval"
	UnstableConst   = "const" // a const_set's value, in Evals
	UnstableDefault = "default"
	UnstableBranch  = "branch" // an if/unless/case that took another arm: Name is where it is, as "path:line:col"
	// kept as on the build machine, which the compiler says; Mask leaves them
	UnstableClass  = "class"  // a constant (Name) naming one of several classes
	UnstableSwitch = "switch" // a variable (Env) that only conditions read, which decides what code is evaluated
	UnstableFixed  = "fixed"  // variables (Env) the load phase does not run without, or with another value of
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

// Defs names the defs in one eval's source whose text the other's does not have ("" for a difference outside every def).
type Defs func(a, b string) []string

// FindUnstable boots again, as Capture did for m, and lists what the two captured differently: with another clock, host
// name and value of each environment variable the first one read (decision 628). gem reports a file of a gem's: a variable
// only the program's own files read, and that is not set, stays unset, since it may switch on something to run. toggles
// reports a variable whose reads are all conditions: nothing can hold its value, only what it chose (nil: none is).
func (m *Manifest) FindUnstable(ctx context.Context, defs Defs, gem func(path string) bool, toggles func(reads []EnvRead) bool) ([]Unstable, error) {
	if m.again == nil || !m.checked() {
		return nil, nil
	}
	isToggle := m.toggles(toggles)
	changes := m.envChanges(gem, isToggle)
	again, fixed := m.bootChanged(ctx, &changes)
	var out []Unstable
	add := func(us []Unstable) { // what another boot found replaces what one only guesses (Soft)
		for _, u := range us {
			i := slices.IndexFunc(out, func(o Unstable) bool { return o.at() == u.at() })
			switch {
			case i < 0:
				out = append(out, u)
			case out[i].Soft:
				out[i] = u
			}
		}
	}
	if again != nil {
		us := m.unstable(again, defs, changes)
		if slices.ContainsFunc(us, isEval) {
			us = append(m.chosenCode(ctx, us, again, defs, changes, isToggle), us...)
			us = slices.DeleteFunc(us, func(u Unstable) bool { return u.Kind == "" })
		}
		add(us)
	}
	if again == nil || m.diverged(again) { // what the changed environment did not reach, the clock's boot judges
		plain, err := m.again(ctx, checkEnv)
		if err != nil { // a boot the moved clock breaks (a certificate that expires) may still run on the real one
			plain, err = m.again(ctx)
		}
		if err != nil {
			return nil, fmt.Errorf("the load phase ran once but not a second time, which rugaroo needs to tell the values Ruby makes anew each run (decision 626): %w", err)
		}
		add(m.unstable(plain, defs, nil))
	}
	add(m.holdingEnv(again, fixed, defs))
	return append(out, fixed...), nil
}

func isEval(u Unstable) bool { return u.Kind == UnstableEval }

// chosenCode tells the evals that differ because a variable chose their code (`return "" unless ENV["DEBUG"]` in what
// writes them) from those that hold a value: with the toggles as they are now, only the second still differ. Those
// stay in us, the others are emptied, and what chose them is returned. It cannot be a value: no line that ran reads the
// variable but to ask whether it is set (toggles), and its text is in neither boot's source.
func (m *Manifest) chosenCode(ctx context.Context, us []Unstable, again *Manifest, defs Defs, changes []envChange, toggles map[string]bool) []Unstable {
	var chose []Unstable
	rest := slices.DeleteFunc(slices.Clone(changes), func(c envChange) bool {
		if !toggles[c.Name] || m.evalsHold(again, c) {
			return false
		}
		chose = append(chose, Unstable{Kind: UnstableSwitch, Name: c.Name, Env: []EnvRead{c.EnvRead}})
		return true
	})
	if len(chose) == 0 {
		return nil
	}
	calm, failed := m.bootChanged(ctx, &rest)
	if calm == nil || len(failed) > 0 { // it says nothing of some variable: what differed stays out
		return nil
	}
	held := map[string]bool{}
	for _, u := range m.unstable(calm, defs, rest) {
		held[u.at()] = isEval(u)
	}
	dropped := false
	for i, u := range us {
		if isEval(u) && !held[u.at()] {
			us[i], dropped = Unstable{}, true
		}
	}
	if !dropped {
		return nil
	}
	return chose
}

// toggles are the variables that only conditions read, by ask. Where some line read the whole environment (Bundler's copy
// of it), the value may have gone anywhere, so then only those that have none now, or one that says on or off.
func (m *Manifest) toggles(ask func(reads []EnvRead) bool) map[string]bool {
	reads := map[string][]EnvRead{}
	for _, r := range m.EnvReads {
		reads[r.Name] = append(reads[r.Name], r)
	}
	out := map[string]bool{}
	for name, rs := range reads {
		v, set := os.LookupEnv(name)
		out[name] = ask != nil && name != "*" && (reads["*"] == nil || !set || envSwitches[strings.ToLower(v)]) && ask(rs)
	}
	return out
}

// evalsHold reports an evaluated source with c's variable's value in it, now or in again, however it got there.
func (m *Manifest) evalsHold(again *Manifest, c envChange) bool {
	v := os.Getenv(c.Name)
	return slices.ContainsFunc(m.Evals, func(e EvalInfo) bool {
		return len(v) >= minEnvText && !envSwitches[strings.ToLower(v)] && strings.Contains(e.Source, v)
	}) ||
		slices.ContainsFunc(again.Evals, func(e EvalInfo) bool { return c.token != "" && strings.Contains(e.Source, c.token) })
}

func (u Unstable) at() string { return fmt.Sprintf("%s %d %s %s", u.Kind, u.Index, u.Owner, u.Name) }

// envChange is another value for one variable, for boot_hook.rb's change_env.
type envChange struct {
	EnvRead
	action string // unset, set, append
	value  string // what is set or appended
	unset  bool   // it is not set now
	token  string // value, when it is a number, which reads as a String, an Integer, a port or a path; its own, so a value made from it names it
}

const (
	firstEnvToken = 40961 // under 65536: a port
	minEnvText    = 4     // a shorter value is found in any text
)

// keptEnv are the variables Ruby itself, its gems and their C libraries need as they are, and those that say where a
// request goes.
func keptEnv(name string) bool {
	switch name {
	case "*", "PATH", "HOME", "SHELL", "PWD", "OLDPWD", "TMPDIR", "TMP", "TEMP", "TZ", "LANG", "TERM":
		return true
	}
	return strings.HasSuffix(strings.ToLower(name), "_proxy") || slices.ContainsFunc([]string{"GEM_", "RUBY", "BUNDLE", "RUGAROO_", "LC_", "LD_", "DYLD_", "XDG_", "SSL_CERT_"}, func(p string) bool { return strings.HasPrefix(name, p) })
}

// envChanges are the variables boot read outside MRI's own library, each with a value it does not have now.
func (m *Manifest) envChanges(gem func(path string) bool, toggles map[string]bool) []envChange {
	reads := map[string]EnvRead{}
	byGem := map[string]bool{}
	add := func(r EnvRead) {
		if old, ok := reads[r.Name]; ok {
			r.Loc, r.Strict = old.Loc, r.Strict || old.Strict
		}
		reads[r.Name] = r
	}
	for _, r := range m.EnvReads {
		byGem[r.Name] = byGem[r.Name] || gem(r.File)
		add(r)
	}
	if all, ok := reads["*"]; ok {
		for _, kv := range os.Environ() {
			all.Name, _, _ = strings.Cut(kv, "=")
			if _, ok := reads[all.Name]; !ok {
				add(all)
			}
		}
	}
	var out []envChange
	for _, name := range sortedKeys(reads) {
		if keptEnv(name) || strings.ContainsAny(name, "=\n") || name == "" {
			continue
		}
		v, set := os.LookupEnv(name)
		token := strconv.Itoa(firstEnvToken + len(out)%20000)
		c := envChange{EnvRead: reads[name], action: "append", value: token, token: token, unset: !set}
		_, notNum := strconv.ParseFloat(v, 64)
		switch {
		case !set && !byGem[name]:
			continue
		case envStage.MatchString(name): // a name gems know: another one is no error, and test is the one that may do least
			c.action, c.value, c.token = "set", "test", ""
			if v == "test" {
				c.value = "development"
			}
		case set && !c.Strict && (toggles[name] || envSwitches[strings.ToLower(v)]):
			c.action = "unset"
		case !set || notNum == nil:
			c.action = "set"
		}
		out = append(out, c)
	}
	return out
}

var envStage = regexp.MustCompile(`(^|_)ENV(IRONMENT)?$`) // RACK_ENV, APP_ENV, RAILS_ENV

// envSwitches are values that say on or off: without the variable, a branch on it goes the other way.
var envSwitches = map[string]bool{"": true, "0": true, "1": true, "true": true, "false": true, "yes": true, "no": true, "on": true, "off": true, "t": true, "f": true, "y": true, "n": true}

// bootChanged boots with changes. Where the load phase fails with them, those its error names stay as they are, or the
// one it read last, and it boots again; in the end all stay. nil when no such boot ran. What had to stay is also returned.
func (m *Manifest) bootChanged(ctx context.Context, changes *[]envChange) (again *Manifest, fixed []Unstable) {
	all := *changes
	start := time.Now()
	patient := false
	for {
		env := []string{checkEnv, "RUGAROO_BOOT_HOST=1"}
		var spec strings.Builder
		for _, c := range *changes {
			fmt.Fprintf(&spec, "%s %s %s\n", c.action, c.value, c.Name)
		}
		if spec.Len() > 0 {
			env = append(env, "RUGAROO_BOOT_ENV="+spec.String())
		}
		got, err := m.againSoon(ctx, env, changedGrace+4*m.took)
		if errors.Is(err, context.DeadlineExceeded) && !patient { // a busy machine, or a server started: which one, a longer wait tells
			patient = true
			got, err = m.againSoon(ctx, env, 6*(changedGrace+4*m.took))
			start = time.Now()
		}
		if err == nil {
			again = got
			break
		}
		if len(*changes) == 0 {
			break
		}
		*changes = withoutCulprits(*changes, err)
		if time.Since(start) > 2*(changedGrace+4*m.took) { // room for one that was stopped
			*changes = nil
		}
	}
	for _, c := range all {
		if !slices.Contains(*changes, c) {
			fixed = append(fixed, Unstable{Kind: UnstableFixed, Name: c.Name, Env: []EnvRead{c.EnvRead}})
		}
	}
	return again, fixed
}

// withoutCulprits is changes less at least one: those whose value err quotes, else the one read last, else (a boot that
// was stopped, and so wrote nothing) those that were not set.
func withoutCulprits(changes []envChange, err error) []envChange {
	named := slices.DeleteFunc(slices.Clone(changes), func(c envChange) bool {
		return c.token != "" && strings.Contains(err.Error(), c.token) || strings.Contains(err.Error(), "$"+c.Name)
	})
	if len(named) < len(changes) {
		return named
	}
	var failed *failedBoot
	if !errors.As(err, &failed) || len(failed.read) == 0 {
		set := slices.DeleteFunc(slices.Clone(changes), func(c envChange) bool { return c.unset })
		if len(set) < len(changes) {
			return set
		}
		return nil
	}
	for _, name := range slices.Backward(failed.read) {
		i := slices.IndexFunc(changes, func(c envChange) bool { return c.Name == name })
		if i >= 0 {
			return slices.Delete(slices.Clone(changes), i, i+1)
		}
	}
	return nil
}

var changedGrace = 10 * time.Second // a variable so tests can shrink it

// againSoon is again for at most limit, a few times what the first boot took: another environment may start a server.
func (m *Manifest) againSoon(ctx context.Context, env []string, limit time.Duration) (*Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return m.again(ctx, env...)
}

func methodKey(d MethodInfo) string {
	return fmt.Sprintf("%s %v %s %s %s", d.Owner, d.Singleton, d.Name, d.Loc, d.Block)
}

func evalKey(e EvalInfo) string {
	name := ""
	if e.Kind == "const_set" {
		name, _, _ = strings.Cut(e.Source, " = ")
	}
	return e.Kind + " " + e.Self + " " + e.Caller + " " + name
}

// diverged reports whether again took another path: it did not make something m has.
func (m *Manifest) diverged(again *Manifest) bool {
	if slices.Contains(twins(m.DefineMethods, again.DefineMethods, methodKey), nil) {
		return true
	}
	for i, e := range twins(m.Evals, again.Evals, evalKey) {
		if e == nil && m.Evals[i].Kind != "run" {
			return true
		}
	}
	for _, owner := range sortedKeys(m.Structs) {
		if slices.Contains(twins(m.Structs[owner], again.Structs[owner], func(p StructProp) string { return p.Name }), nil) {
			return true
		}
	}
	return false
}

// from names the variables of changes a text of again holds the value of, where read (what the value's own lines read)
// says so if it can; else all of read.
func from(changes []envChange, text string, read []EnvRead) []EnvRead {
	var out, near []EnvRead
	for _, c := range changes {
		if c.token == "" || !strings.Contains(text, c.token) {
			continue
		}
		out = append(out, c.EnvRead)
		for _, r := range read {
			if r.Name == c.Name {
				near = append(near, r)
			}
		}
	}
	switch {
	case len(near) > 0:
		return near
	case len(out) > 0:
		return out
	}
	return read
}

// heldEnv finds the variables whose very value a text holds: of those boot read, or only of fixed.
func (m *Manifest) heldEnv(text string, fixed []Unstable, all bool) []EnvRead {
	var out []EnvRead
	for _, r := range m.EnvReads {
		v := os.Getenv(r.Name)
		if len(v) < minEnvText || keptEnv(r.Name) || slices.ContainsFunc(out, func(o EnvRead) bool { return o.Name == r.Name }) ||
			!all && !slices.ContainsFunc(fixed, func(u Unstable) bool { return u.Name == r.Name }) {
			continue
		}
		if strings.Contains(text, v) || strings.Contains(text, strings.Trim(strconv.Quote(v), `"`)) {
			out = append(out, r)
		}
	}
	return out
}

// holdingEnv lists what holds a variable's very value where no boot could tell: again did not make it, or could not run
// with another value of the variable (fixed).
func (m *Manifest) holdingEnv(again *Manifest, fixed []Unstable, defs Defs) []Unstable {
	if again == nil {
		again = &Manifest{}
	}
	var out []Unstable
	methods := twins(m.DefineMethods, again.DefineMethods, methodKey)
	for i, d := range m.DefineMethods {
		for _, name := range sortedKeys(d.Captures) {
			if env := m.heldEnv(d.Captures[name], fixed, methods[i] == nil); env != nil && !heldProc(d.Captures[name]) {
				out = append(out, Unstable{Kind: UnstableCapture, Index: i, Name: name, Env: env})
			}
		}
	}
	evals := twins(m.Evals, again.Evals, evalKey)
	for i, e := range m.Evals {
		env := m.heldEnv(e.Source, fixed, evals[i] == nil)
		switch {
		case env == nil || e.Kind == "run":
		case e.Kind == "const_set":
			out = append(out, Unstable{Kind: UnstableConst, Index: i, Env: env})
		default:
			other := e.Source
			for _, r := range env {
				other = strings.ReplaceAll(other, os.Getenv(r.Name), "_")
			}
			for _, d := range defs(e.Source, other) {
				out = append(out, Unstable{Kind: UnstableEval, Index: i, Name: d, Env: env})
			}
		}
	}
	for _, owner := range sortedKeys(m.Structs) {
		props := twins(m.Structs[owner], again.Structs[owner], func(p StructProp) string { return p.Name })
		for i, p := range m.Structs[owner] {
			if env := m.heldEnv(p.Default, fixed, props[i] == nil); env != nil {
				out = append(out, Unstable{Kind: UnstableDefault, Index: i, Owner: owner, Env: env})
			}
		}
	}
	return out
}

// unstable lists what m and again have otherwise. again had the environment's changes; where it has no twin of
// something, only a boot without them (nil) can tell.
func (m *Manifest) unstable(again *Manifest, defs Defs, changes []envChange) []Unstable {
	var out []Unstable
	methods := twins(m.DefineMethods, again.DefineMethods, methodKey)
	for i, d := range m.DefineMethods {
		for _, name := range sortedKeys(d.Captures) {
			lit, other := d.Captures[name], ""
			if methods[i] != nil {
				other = methods[i].Captures[name]
			}
			switch {
			case lit == other || methods[i] == nil && changes != nil:
				if len(d.Env) > 0 && isPlain(lit) && lit != ":"+d.Name && lit != strconv.Quote(d.Name) {
					out = append(out, Unstable{Kind: UnstableCapture, Index: i, Name: name, Env: d.Env, Soft: true})
				}
				continue
			case len(d.Env) > 0 || changes != nil: // a variable that is not set may leave nil, whatever both boots have
				out = append(out, Unstable{Kind: UnstableCapture, Index: i, Name: name, Env: from(changes, other, d.Env)})
				continue
			}
			cls := litClass(lit)
			if litClass(other) != cls {
				cls = ""
			}
			out = append(out, Unstable{Kind: UnstableCapture, Index: i, Name: name, Class: cls})
		}
	}
	out = append(out, m.unstableEvals(again, defs, changes)...)
	for _, owner := range sortedKeys(m.Structs) {
		props := twins(m.Structs[owner], again.Structs[owner], func(p StructProp) string { return p.Name })
		for i, p := range m.Structs[owner] {
			switch {
			case p.Default == "" || props[i] == nil && changes != nil:
			case props[i] == nil:
				out = append(out, Unstable{Kind: UnstableDefault, Index: i, Owner: owner})
			case props[i].Default != p.Default:
				out = append(out, Unstable{Kind: UnstableDefault, Index: i, Owner: owner, Env: from(changes, props[i].Default, nil)})
			}
		}
	}
	branches := twins(m.Branches, again.Branches, BranchInfo.at)
	for i, b := range m.Branches {
		if branches[i] != nil && !slices.Equal(b.ran(), branches[i].ran()) {
			out = append(out, Unstable{Kind: UnstableBranch, Name: b.at(), ByEnv: len(changes) > 0})
		}
	}
	for _, k := range sortedKeys(m.ConstClasses) {
		if other, ok := again.ConstClasses[k]; ok && other != m.ConstClasses[k] && len(changes) > 0 {
			out = append(out, Unstable{Kind: UnstableClass, Name: k})
		}
	}
	return out
}

func (m *Manifest) unstableEvals(again *Manifest, defs Defs, changes []envChange) []Unstable {
	var out []Unstable
	evals := twins(m.Evals, again.Evals, evalKey)
	for i, e := range m.Evals {
		if e.Kind == "run" { // the trace's own, which boot never sees and its site compares (decision 374)
			continue
		}
		other := ""
		if evals[i] != nil {
			other = evals[i].Source
		}
		switch {
		case other == e.Source || evals[i] == nil && changes != nil:
			if e.Kind == "const_set" && len(e.Env) > 0 {
				out = append(out, Unstable{Kind: UnstableConst, Index: i, Env: e.Env, Soft: true})
			}
		case e.Kind == "const_set":
			out = append(out, Unstable{Kind: UnstableConst, Index: i, Env: from(changes, other, e.Env)})
		default:
			for _, d := range defs(e.Source, other) {
				out = append(out, Unstable{Kind: UnstableEval, Index: i, Name: d, Env: from(changes, other, e.Env)})
			}
		}
	}
	return out
}

// isPlain reports a literal that is data: no Proc, no constant that holds the object, no Mutex.
func isPlain(lit string) bool {
	return lit != "" && !heldProc(lit) && !strings.HasPrefix(lit, "::") && (lit[0] < 'A' || lit[0] > 'Z')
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
func (m *Manifest) Mask(us []Unstable, dropDefs func(src string, u []Unstable) string) *Manifest {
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
	evalDefs, branches := map[int][]Unstable{}, map[string]Unstable{}
	cloned := map[int]bool{}
	for _, u := range us {
		switch {
		case u.Kind == UnstableCapture && u.Index < len(out.DefineMethods):
			d := &out.DefineMethods[u.Index]
			if !cloned[u.Index] {
				cloned[u.Index] = true
				d.Captures = maps.Clone(d.Captures)
				d.EnvCaptures = nil
			}
			d.EnvCaptures = append(d.EnvCaptures, u)
			if u.Soft && d.Block != "" || d.Captures == nil { // the call cannot name the Proc's locals: boot's value stays, and the compiler says so
				continue
			}
			d.Captures[u.Name] = UnstableLit(u.Class)
		case u.Kind == UnstableEval && u.Index < len(out.Evals):
			evalDefs[u.Index] = append(evalDefs[u.Index], u)
		case u.Kind == UnstableBranch:
			branches[u.Name] = u
		case u.Kind == UnstableConst && u.Index < len(out.Evals):
			out.Evals[u.Index].Unstable = []Unstable{u}
			if !u.Soft {
				name, _, _ := strings.Cut(out.Evals[u.Index].Source, " = ")
				out.Evals[u.Index].Source = name + " = " + UnstableLit("") + "\n"
			}
		case u.Kind == UnstableDefault && u.Index < len(structs[u.Owner]):
			structs[u.Owner][u.Index].Default = UnstableLit("")
		}
	}
	if len(branches) > 0 {
		out.Branches = slices.Clone(m.Branches)
		for i, b := range out.Branches {
			u, ok := branches[b.at()]
			switch {
			case ok && u.ByEnv:
				out.Branches[i].Env = true
			case ok:
				out.Branches[i] = b.bothArms()
			}
		}
	}
	for i, u := range evalDefs {
		out.Evals[i].Source, out.Evals[i].Unstable = dropDefs(out.Evals[i].Source, u), u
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

// heldProc is a captured Proc's record, its literal's place rather than a value (`proc@file:line`, `lambda@file:line`).
func heldProc(lit string) bool {
	return strings.HasPrefix(lit, "proc@") || strings.HasPrefix(lit, "lambda@")
}
