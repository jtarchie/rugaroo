package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Case is a few lines of Ruby that print something. A program is a list of them.
type Case struct {
	Key  string // what differences are grouped by: "Array#sort {|a, b|}"
	Decl string // top-level definitions, before every case
	Body string // the statements, run in a method of their own

	smaller func() []Case // the case with one part made simpler, the biggest steps first; nil for a written one
}

// Kind is what comparing one case found.
type Kind string

// The table of outcomes (decision 639). silent, broken, crash and hang are bugs.
const (
	same     Kind = "same"
	silent   Kind = "silent"        // rugaroo answered, and Ruby answered something else or raised
	raised   Kind = "raises"        // rugaroo raised where Ruby answered
	otherErr Kind = "other error"   // both raised, different classes
	message  Kind = "other message" // both raised the same class with another message
	refused  Kind = "refused"       // a clear compile error
	broken   Kind = "broken Go"     // go build failed, or the compiler itself crashed
	crash    Kind = "crash"         // the program died where Ruby went on
	hang     Kind = "hang"          // it, or its compile, ran out of time, twice
	unusable Kind = "unusable"      // Ruby cannot judge it: it hangs, dies, or answers differently twice
)

func (k Kind) bug() bool { return k == silent || k == broken || k == crash || k == hang }

// Result is one case's outcome with what each side printed.
type Result struct {
	Case
	Kind      Kind
	Ruby, Rug string
	vague     bool // the whole program failed, and nothing says which case did it
}

type runner struct {
	rugaroo string // the binary under test
	ruby    string
	cache   string        // GOCACHE for the generated programs; "" keeps the caller's
	limit   int64         // its size limit in bytes
	lock    *os.File      // held while this run uses the cache
	timeout time.Duration // for one run of a program; a compile gets ten times that
	mu      sync.RWMutex  // held for writing while the cache is emptied
}

const caseEnd = "== end"

// render writes the program. The case names are indexes, so a case keeps its name when others are taken out. A plain
// program is one case without the wrapping, as a reader would write it.
func render(cases map[int]Case, plain bool) string {
	var defs, bodies, calls strings.Builder
	order := sortedKeys(cases)
	for _, i := range order {
		c := cases[i]
		id := strconv.Itoa(i)
		if c.Decl != "" {
			defs.WriteString(strings.ReplaceAll(c.Decl, "ID", id) + "\n")
		}
		body := strings.TrimRight(strings.ReplaceAll(c.Body, "ID", id), "\n")
		if plain {
			bodies.WriteString(body + "\n")
			continue
		}
		fmt.Fprintf(&bodies, "def case_%d\n  %s\n  nil\nend\n", i, strings.ReplaceAll(body, "\n", "\n  "))
		fmt.Fprintf(&calls, "run(\"%d\") { case_%d }\n", i, i)
	}
	text := defs.String() + bodies.String()
	if plain {
		return header(text) + text
	}
	return "$stdout.sync = true\n" + header(text) + runDef + text + calls.String() + "puts \"" + caseEnd + "\"\n"
}

const runDef = `#: (String) { () -> void } -> void
def run(name)
  puts "== #{name}"
  yield
rescue Exception => e
  puts "!! #{e.class}: #{e.message}"
end
`

func sortedKeys[V any](m map[int]V) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// run compares every case of one program. A case that is refused, or that ends the program, is noted, taken out, and
// the rest is tried again.
func (r *runner) run(ctx context.Context, cases []Case) []Result {
	results := make([]Result, len(cases))
	left := map[int]Case{}
	for i, c := range cases {
		results[i] = Result{Case: c, Kind: unusable}
		left[i] = c
	}
	r.attempt(ctx, left, results)
	return results
}

func (r *runner) attempt(ctx context.Context, left map[int]Case, results []Result) {
	for len(left) > 0 && ctx.Err() == nil {
		id, res, ok := r.once(ctx, left)
		if ok {
			for i, c := range res {
				c.Case = left[i]
				results[i] = c
			}
			return
		}
		c := res[id]
		if len(left) > 1 && c.vague && !c.Kind.bug() {
			r.blame(ctx, left, results, id, c)
			return
		}
		if len(left) > 1 && c.Kind.bug() { // a busy machine looks like a hang, a neighbour can cause a crash, and Go's errors name the wrong line: ask again alone
			r.attempt(ctx, map[int]Case{id: left[id]}, results)
			if results[id].Kind != c.Kind {
				r.blame(ctx, left, results, id, c)
				return
			}
		} else {
			c.Case = left[id]
			results[id] = c
		}
		delete(left, id)
	}
}

// blame looks for the case that breaks a program in each half of it. If each half works, it takes both, and the case
// at id stands for the program: shrinking finds what it needs beside it.
func (r *runner) blame(ctx context.Context, left map[int]Case, results []Result, id int, c Result) {
	keys := sortedKeys(left)
	found := false
	for _, half := range [][]int{keys[:len(keys)/2], keys[len(keys)/2:]} {
		part := map[int]Case{}
		for _, k := range half {
			part[k] = left[k]
		}
		r.attempt(ctx, part, results)
		found = found || slices.ContainsFunc(half, func(k int) bool { return results[k].Kind == c.Kind })
	}
	if !found && ctx.Err() == nil && c.Kind.bug() {
		c.Case = results[id].Case
		c.Rug += "\n(only beside other cases)"
		results[id] = c
	}
}

// once builds and runs the program one time. ok means every case has a result; otherwise id is the case to take out,
// with its result: the first one when the failure names none.
func (r *runner) once(ctx context.Context, cases map[int]Case) (int, map[int]Result, bool) {
	dir, err := os.MkdirTemp("", "difftest-")
	if err != nil {
		return stop(cases, unusable, err.Error())
	}
	defer func() { _ = os.RemoveAll(dir) }()
	src := render(cases, false)
	err = os.WriteFile(filepath.Join(dir, "main.rb"), []byte(src), 0o600)
	if err != nil {
		return stop(cases, unusable, err.Error())
	}
	k, errText := r.build(ctx, dir)
	if k != same {
		id := caseAt(src, errText)
		if id < 0 && len(cases) > 1 {
			return stop(cases, k, errText)
		}
		id = max(id, sortedKeys(cases)[0])
		c := Result{Kind: k, Rug: errText}
		if k.bug() && len(cases) == 1 { // what Ruby says of it, so that shrinking does not end at a program that is wrong in Ruby too
			c.Ruby = r.exec(ctx, dir, r.ruby, "--disable-gems", "-W0", "main.rb").out[id]
		}
		return id, map[int]Result{id: c}, false
	}
	want := r.exec(ctx, dir, r.ruby, "--disable-gems", "-W0", "main.rb")
	if want.last >= 0 {
		return want.last, map[int]Result{want.last: {Kind: unusable, Ruby: want.err}}, false
	}
	if !want.ended {
		return stop(cases, unusable, want.err)
	}
	got := r.exec(ctx, dir, "./prog")
	if got.last >= 0 {
		return got.last, map[int]Result{got.last: {Kind: got.kind, Ruby: want.out[got.last], Rug: strings.TrimSpace(got.out[got.last] + "\n" + got.err)}}, false
	}
	if !got.ended {
		return stop(cases, got.kind, got.err)
	}
	return -1, r.compareAll(ctx, dir, cases, want, got), true
}

func stop(cases map[int]Case, k Kind, why string) (int, map[int]Result, bool) {
	id := sortedKeys(cases)[0]
	return id, map[int]Result{id: {Kind: k, Rug: why, vague: true}}, false
}

func (r *runner) compareAll(ctx context.Context, dir string, cases map[int]Case, want, got output) map[int]Result {
	res := map[int]Result{}
	var again output
	for i := range cases {
		k := compare(want.out[i], got.out[i])
		if k != same { // Ruby must agree with itself before it can judge
			if again.out == nil {
				again = r.exec(ctx, dir, r.ruby, "--disable-gems", "-W0", "main.rb")
			}
			if again.out[i] != want.out[i] || address.MatchString(want.out[i]) {
				k = unusable
			}
		}
		res[i] = Result{Kind: k, Ruby: want.out[i], Rug: got.out[i]}
	}
	return res
}

var address = regexp.MustCompile(`0x[0-9a-f]{6,}`)

// compare judges what one case printed: lines, then `!! Class: message` when it raised.
func compare(ruby, rug string) Kind {
	if ruby == rug {
		return same
	}
	rubyOut, rubyClass := splitError(ruby)
	rugOut, rugClass := splitError(rug)
	switch {
	case rugClass != "" && rubyClass == "" && strings.HasPrefix(rubyOut, rugOut):
		return raised
	case rugClass == "" || rubyClass == "" || rubyOut != rugOut:
		return silent
	case rugClass != rubyClass:
		return otherErr
	}
	return message
}

// splitError is what came before the exception, and its class.
func splitError(s string) (out, class string) {
	i := strings.LastIndex("\n"+s, "\n!! ")
	if i < 0 {
		return s, ""
	}
	class, _, _ = strings.Cut(s[i+3:], ": ")
	return s[:i], class
}

var errLine = regexp.MustCompile(`main\.rb:(\d+)`)

// caseAt is the case the first line number in a compile error lands in, or -1.
func caseAt(src, errText string) int {
	m := errLine.FindStringSubmatch(errText)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	lines := strings.Split(src, "\n")
	if n <= len(lines) && strings.HasPrefix(lines[n-1], "#:") { // a signature belongs to the def below it
		n++
	}
	for n = min(n, len(lines)) - 1; n >= 0; n-- {
		if d := defLine.FindStringSubmatch(lines[n]); d != nil {
			id, _ := strconv.Atoi(d[1])
			return id
		}
		if strings.HasPrefix(lines[n], "end") || strings.HasPrefix(lines[n], "run(") {
			break
		}
	}
	return -1
}

var defLine = regexp.MustCompile(`^(?:def|class) \w+?_(\d+)\b`)

// build compiles main.rb into dir/prog.
func (r *runner) build(ctx context.Context, dir string) (Kind, string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := r.command(ctx, 10*r.timeout, dir, r.rugaroo, "build", "-gcflags=-l", "-o", "prog", "main.rb")
	text := noWarnings(out.stderr)
	switch {
	case out.timedOut:
		return hang, "the compile did not end"
	case out.err == nil:
		return same, ""
	case strings.Contains(text, "goroutine ") || strings.Contains(text, "internal error") || strings.Contains(text, "# gen"):
		return broken, clip(text, 12)
	}
	return refused, clip(text, 2)
}

func noWarnings(s string) string {
	return strings.TrimSpace(strings.Join(slices.DeleteFunc(strings.Split(s, "\n"), func(l string) bool { return strings.HasPrefix(l, "warning:") }), "\n"))
}

func clip(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[:min(n, len(lines))], "\n")
}

// output is a program's run, cut into cases.
type output struct {
	out   map[int]string
	ended bool   // it reached the last line
	last  int    // the case it died or hung in, or -1
	kind  Kind   // crash or hang, when it did not end
	err   string // the end of its stderr
}

func (r *runner) exec(ctx context.Context, dir, bin string, args ...string) output {
	p := r.command(ctx, r.timeout, dir, bin, args...)
	o := output{out: map[int]string{}, last: -1, kind: crash, err: clip(p.stderr, 4)}
	if p.timedOut {
		o.kind, o.err = hang, "it did not end"
	}
	id := -1
	for _, part := range strings.Split("\n"+p.stdout, "\n== ")[1:] {
		name, text, _ := strings.Cut(part, "\n")
		if name == "end" {
			o.ended = true
			return o
		}
		id, _ = strconv.Atoi(name)
		o.out[id] = strings.TrimRight(text, "\n")
	}
	o.last = id
	return o
}

type process struct {
	stdout, stderr string
	timedOut       bool
	err            error
}

// command runs one program with a small fixed environment, and kills its whole process group when time is up.
func (r *runner) command(ctx context.Context, limit time.Duration, dir, bin string, args ...string) process {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // rugaroo, Ruby, or the program just built
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + dir, "LANG=en_US.UTF-8", "TZ=UTC", "RUGAROO_NO_INFER_CACHE=1"}
	if r.cache != "" {
		cmd.Env = append(cmd.Env, "GOCACHE="+r.cache)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return process{out.String(), errOut.String(), errors.Is(ctx.Err(), context.DeadlineExceeded), err}
}

// trim empties the tool's own build cache once it is over the limit, while nothing is being built. It only ever
// touches a directory this tool made.
func (r *runner) trim() {
	if r.cache == "" {
		return
	}
	var size int64
	_ = filepath.WalkDir(r.cache, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // a file just gone counts for nothing
		}
		info, err := d.Info()
		if err == nil {
			size += info.Size()
		}
		return nil
	})
	if size < r.limit {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	err := os.RemoveAll(r.cache)
	if err != nil {
		fmt.Fprintln(os.Stderr, "difftest: cache:", err)
	}
}

// runFile runs written cases; a file without `# case:` lines runs as it is, so that it may hold anything.
func (r *runner) runFile(ctx context.Context, cases []Case) []Result {
	if len(cases) != 1 || cases[0].Decl != "" {
		return r.run(ctx, cases)
	}
	res := Result{Case: cases[0]}
	dir, err := os.MkdirTemp("", "difftest-")
	if err != nil {
		res.Kind, res.Rug = unusable, err.Error()
		return []Result{res}
	}
	defer func() { _ = os.RemoveAll(dir) }()
	err = os.WriteFile(filepath.Join(dir, "main.rb"), []byte(cases[0].Body), 0o600)
	if err != nil {
		res.Kind, res.Rug = unusable, err.Error()
		return []Result{res}
	}
	res.Kind, res.Rug = r.build(ctx, dir)
	if res.Kind != same {
		return []Result{res}
	}
	res.Ruby = r.plain(ctx, dir, r.ruby, "--disable-gems", "-W0", "main.rb")
	res.Rug = r.plain(ctx, dir, "./prog")
	res.Kind = compare(res.Ruby, res.Rug)
	return []Result{res}
}

var uncaught = regexp.MustCompile(`(?m)^(?:.*?: )?(.*) \(([A-Z][\w:]*)\)$`)

// plain is what a whole program printed, with the exception that ended it written as a case's is.
func (r *runner) plain(ctx context.Context, dir, bin string, args ...string) string {
	p := r.command(ctx, r.timeout, dir, bin, args...)
	out := strings.TrimRight(p.stdout, "\n")
	if p.err == nil {
		return out
	}
	if m := uncaught.FindStringSubmatch(p.stderr); m != nil {
		return strings.TrimPrefix(out+"\n!! "+m[2]+": "+m[1], "\n")
	}
	return out + "\n!! " + clip(p.stderr, 2)
}
