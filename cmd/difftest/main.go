// Command difftest writes small Ruby programs, runs each with Ruby and with rugaroo, and reports every difference (decision 639).
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

type options struct {
	seed      uint64
	time      time.Duration
	n, jobs   int
	size      int
	only      string
	knownDir  string
	verbose   bool
	shrinking time.Duration
	save      string
	print     int
}

func main() {
	var o options
	r := runner{}
	flag.Uint64Var(&o.seed, "seed", 0, "make the same programs again (default: a new one each run, printed)")
	flag.DurationVar(&o.time, "time", time.Minute, "how long to make programs; shrinking what they found comes after")
	flag.IntVar(&o.n, "n", 0, "make this many programs, whatever time they take")
	flag.IntVar(&o.jobs, "j", 4, "programs built and run at once")
	flag.IntVar(&o.size, "cases", 40, "cases in a program")
	flag.StringVar(&o.only, "only", "", "only these areas, as array,hash")
	flag.StringVar(&o.knownDir, "known", "testdata/difftest/known", "directory of the known differences")
	flag.BoolVar(&o.verbose, "v", false, "also make small programs of what only raises, and list the errors that differ in class or message and why cases were refused")
	flag.DurationVar(&o.shrinking, "shrink", 10*time.Minute, "stop shrinking after this long; what is left is reported as it was found")
	flag.StringVar(&o.save, "save", "", "also write each reported program to a file in this directory, which difftest DIR runs again")
	flag.IntVar(&o.print, "print", -1, "print this program of -seed instead of running any")
	flag.StringVar(&r.rugaroo, "rugaroo", "", "the rugaroo to test (default: built from this checkout)")
	flag.DurationVar(&r.timeout, "timeout", 10*time.Second, "time limit for running a program; its compile gets ten times that")
	cache, _ := os.UserCacheDir()
	flag.StringVar(&r.cache, "cache", filepath.Join(cache, "rugaroo-difftest", "go-build"), "Go build cache of its own, emptied when it passes -cache-mb")
	mb := flag.Int64("cache-mb", 4000, "size limit of that cache")
	flag.Parse()
	r.limit = *mb << 20
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	bugs, err := difftest(ctx, &r, o, flag.Args())
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "difftest:", err)
		os.Exit(2)
	}
	if bugs > 0 {
		os.Exit(1)
	}
}

// difftest runs the files it is given, or programs it makes, and answers how many new bugs it found.
func difftest(ctx context.Context, r *runner, o options, paths []string) (int, error) {
	tmp, err := os.MkdirTemp("", "difftest-bin-")
	if err != nil {
		return 0, err //nolint:wrapcheck // the *PathError names it
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	err = r.setup(ctx, tmp, ".mri-version")
	if err != nil {
		return 0, err
	}
	list, err := readKnown(o.knownDir)
	if err != nil {
		return 0, err
	}
	if o.save != "" {
		err = os.MkdirAll(o.save, 0o750)
		if err != nil {
			return 0, err //nolint:wrapcheck // the *PathError names it
		}
	}
	s := &session{runner: r, options: o, known: list, kinds: map[Kind]int{}, reasons: map[string]int{}, groups: map[string][]*group{}}
	if len(paths) > 0 {
		return s.files(ctx, paths)
	}
	return s.generate(ctx)
}

// setup finds Ruby, which must be the release versionFile names (decision 413), and builds rugaroo.
func (r *runner) setup(ctx context.Context, tmp, versionFile string) error {
	want, err := os.ReadFile(versionFile) //nolint:gosec // the repo's own file
	if err != nil {
		return fmt.Errorf("run it at the top of the repo: %w", err)
	}
	out, err := exec.CommandContext(ctx, "ruby", "-e", "puts RUBY_VERSION, RbConfig.ruby").Output() // the program itself, not a version manager's shim, which is slow
	if err != nil {
		return fmt.Errorf("ruby: %w", err)
	}
	version, ruby, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if version != strings.TrimSpace(string(want)) {
		return fmt.Errorf("ruby is %s, and .mri-version says %s", version, strings.TrimSpace(string(want)))
	}
	r.ruby = ruby
	err = r.takeCache()
	if err != nil {
		return err
	}
	if r.rugaroo != "" {
		r.rugaroo, err = filepath.Abs(r.rugaroo)
		return err //nolint:wrapcheck // only fails with no working directory
	}
	r.rugaroo = filepath.Join(tmp, "rugaroo")
	out, err = exec.CommandContext(ctx, "go", "build", "-o", r.rugaroo, "github.com/rugaroo-ruby/rugaroo/cmd/rugaroo").CombinedOutput() //nolint:gosec // our own command
	if err != nil {
		return fmt.Errorf("building rugaroo: %w\n%s", err, out)
	}
	return nil
}

// takeCache holds r.cache until the process ends, or the first free one of cache-2, cache-3, ... when another run has
// it: a run empties its cache, which another's builds would be reading.
func (r *runner) takeCache() error {
	if r.cache == "" {
		return nil
	}
	first := r.cache
	for n := 2; ; n++ {
		err := os.MkdirAll(r.cache, 0o750)
		if err != nil {
			return err //nolint:wrapcheck // the *PathError names it
		}
		r.lock, err = os.OpenFile(r.cache+".lock", os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		err = syscall.Flock(int(r.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		_ = r.lock.Close()
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("locking %s: %w", r.cache, err)
		}
		r.cache = fmt.Sprintf("%s-%d", first, n)
	}
}

// session collects what a run finds.
type session struct {
	*runner
	options

	known    []*known
	mu       sync.Mutex
	programs int
	cases    int
	kinds    map[Kind]int
	reasons  map[string]int
	groups   map[string][]*group // the smallest few cases of each kind and method; the counts add up to all of them
}

// each runs do for 0, 1, ... on o.jobs goroutines until it answers false.
func (s *session) each(do func(i int) bool) {
	var wg sync.WaitGroup
	next := make(chan int)
	stop := make(chan struct{})
	var once sync.Once
	for range s.jobs {
		wg.Go(func() {
			for i := range next {
				if !do(i) {
					once.Do(func() { close(stop) })
					return
				}
			}
		})
	}
	for i := 0; ; i++ {
		select {
		case next <- i:
			continue
		case <-stop:
		}
		break
	}
	close(next)
	wg.Wait()
}

func (s *session) files(ctx context.Context, paths []string) (int, error) {
	var programs [][]Case
	for _, p := range paths {
		cs, err := readCases(p)
		if err != nil {
			return 0, err
		}
		programs = append(programs, cs...)
	}
	bugs := 0
	s.each(func(i int) bool {
		if i >= len(programs) || ctx.Err() != nil {
			return false
		}
		results := s.runFile(ctx, programs[i])
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, r := range results {
			s.kinds[r.Kind]++
			if r.Kind == same {
				continue
			}
			fmt.Printf("%s: %s\n%s", r.Kind, r.Key, sides(r))
			if r.Kind.bug() {
				bugs++
			}
		}
		return true
	})
	fmt.Println(s.counts())
	return bugs, nil
}

func (s *session) generate(ctx context.Context) (int, error) {
	if s.seed == 0 {
		s.seed = rand.Uint64N(1_000_000) + 1 //nolint:gosec // a seed to print
	}
	methods := parseMethods(methodsText)
	areas, err := allAreas(methods, s.only)
	if err != nil {
		return 0, err
	}
	g := generator{s.seed, areas, methods, s.size}
	if s.print >= 0 {
		program := map[int]Case{}
		for i, c := range g.program(s.print) {
			program[i] = c
		}
		fmt.Print(render(program, false))
		return 0, nil
	}
	fmt.Printf("seed %d\n", s.seed)
	began := time.Now()
	s.each(func(i int) bool {
		if ctx.Err() != nil || s.n > 0 && i >= s.n || s.n == 0 && time.Since(began) > s.time {
			return false
		}
		cases := g.program(i)
		s.add(i, cases, s.run(ctx, cases))
		s.trim()
		return true
	})
	spent := time.Since(began)
	stale := s.stale(ctx)
	groups := s.shrinkAll(ctx)
	return s.report(groups, stale, spent), nil
}

// add files a program's results under the method and the kind of difference.
func (s *session) add(number int, cases []Case, results []Result) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.programs++
	s.cases += len(cases)
	for _, r := range results {
		if r.Kind != same && r.Kind != refused && r.Kind != unusable {
			if i := slices.IndexFunc(s.known, func(k *known) bool { return k.explains(r) }); i >= 0 {
				s.known[i].hits++
				s.kinds["known"]++
				continue
			}
		}
		s.kinds[r.Kind]++
		if r.Kind == refused {
			s.reasons[strings.TrimPrefix(errLine.ReplaceAllString(clip(r.Rug, 1), ""), "rugaroo: : ")]++
		}
		if !r.Kind.bug() && r.Kind != raised && (!s.verbose || r.Kind != otherErr && r.Kind != message) {
			continue
		}
		key := string(r.Kind) + " " + strings.SplitN(r.Key, " ", 2)[0]
		s.groups[key] = keep(s.groups[key], &group{Result: r, program: cases, number: number, count: 1})
	}
}

// kept is how many cases of one kind and method are worth making small: the smallest may turn out to show another
// method's bug (shrinkMethod), and a language area is many things.
const kept = 5

func keep(gs []*group, g *group) []*group {
	gs = append(gs, g)
	slices.SortStableFunc(gs, func(a, b *group) int {
		return cmp.Or(cmp.Compare(len(a.Decl)+len(a.Body), len(b.Decl)+len(b.Body)), cmp.Compare(a.number, b.number), strings.Compare(a.Body, b.Body))
	})
	for len(gs) > kept {
		last := len(gs) - 1
		gs[0].count += gs[last].count
		gs = gs[:last]
	}
	return gs
}

// stale lists the known differences whose own program no longer differs.
func (s *session) stale(ctx context.Context) []string {
	var out []string
	s.each(func(i int) bool {
		if i >= len(s.known) || ctx.Err() != nil {
			return false
		}
		if k := s.known[i]; !slices.ContainsFunc(s.runFile(ctx, k.cases), func(r Result) bool { return r.Kind != same }) {
			s.mu.Lock()
			out = append(out, k.file)
			s.mu.Unlock()
		}
		return true
	})
	slices.Sort(out)
	return out
}

// shrinkAll makes every group's program small, the bugs first, and joins those that turn out to be the same.
func (s *session) shrinkAll(ctx context.Context) []*group {
	lists := slices.Collect(maps.Values(s.groups))
	slices.SortFunc(lists, func(a, b []*group) int { return a[0].compare(b[0]) })
	small, cancel := context.WithTimeout(ctx, s.shrinking)
	defer cancel()
	s.each(func(i int) bool {
		if i >= len(lists) || ctx.Err() != nil {
			return false
		}
		if lists[i][0].Kind.bug() || s.verbose {
			lists[i] = s.shrinkMethod(small, lists[i])
		} else {
			lists[i] = upTo(lists[i], 0)
		}
		return true
	})
	groups := slices.Concat(lists...)
	slices.SortFunc(groups, (*group).compare)
	return slices.CompactFunc(groups, func(a, b *group) bool { // the same program in the end, but for its numbers: one bug, met twice
		if a.Kind != b.Kind || a.shape() != b.shape() || a.Program == "" {
			return false
		}
		a.count += b.count
		return true
	})
}

// shrinkMethod makes the cases of one method small until one still calls it: `clone` alone may be what the first one
// shows. Every case of a language area counts.
func (s *session) shrinkMethod(ctx context.Context, gs []*group) []*group {
	for i, g := range gs {
		method := strings.Fields(g.Key)[0]
		smaller := *g
		s.shrink(ctx, &smaller)
		s.trim()
		if ctx.Err() == nil {
			*g = smaller
		}
		if language[g.Key] == nil && (ctx.Err() != nil || strings.Fields(g.Key)[0] == method) {
			return upTo(gs, i)
		}
	}
	return gs
}

// upTo leaves out the cases after i, which stands for them.
func upTo(gs []*group, i int) []*group {
	for _, g := range gs[i+1:] {
		gs[i].count += g.count
	}
	if i > 0 { // the first was counted for every case not kept
		gs[i].count += gs[0].count - 1
		gs[0].count = 1
	}
	return gs[:i+1]
}

func (g *group) compare(h *group) int {
	return cmp.Or(rank(g.Kind)-rank(h.Kind), strings.Compare(g.Key, h.Key), strings.Compare(g.shape(), h.shape()), strings.Compare(g.Program, h.Program))
}

func rank(k Kind) int {
	return slices.Index([]Kind{silent, broken, crash, hang, raised, otherErr, message}, k)
}

func (s *session) report(groups []*group, stale []string, spent time.Duration) int {
	bugs := 0
	for i, g := range groups {
		if g.Kind.bug() {
			bugs++
		}
		note := g.note(s.verbose)
		if g.Program == "" {
			g.Program = render(map[int]Case{0: g.Case}, true)
		}
		s.write(fmt.Sprintf("%03d_%s.rb", i, strings.ReplaceAll(string(g.Kind), " ", "_")), g.Program)
		if g.Kind.bug() || s.verbose {
			fmt.Printf("\n--- %s: %s (%d cases; program %d%s)\n%s%s", g.Kind, g.Key, g.count, g.number, note, g.Program, sides(g.Result))
			continue
		}
		if i == bugs {
			fmt.Println()
		}
		_, says, _ := strings.Cut("\n"+g.Rug, "\n!! ")
		fmt.Printf("%s: %s (%d cases; program %d): %s\n", g.Kind, g.Key, g.count, g.number, clip(says, 1))
	}
	fmt.Println()
	for _, k := range s.known {
		if k.hits > 0 {
			fmt.Printf("known, %d times: %s: %s\n", k.hits, k.file, k.why)
		}
	}
	for _, f := range stale {
		fmt.Printf("known no longer: %s: the two agree now, take it out\n", f)
	}
	if s.verbose {
		s.reportReasons()
	}
	fmt.Printf("seed %d: %d programs, %d cases in %s (%.0f cases a minute): %s\n", s.seed, s.programs, s.cases, spent.Round(time.Second), float64(s.cases)/spent.Minutes(), s.counts())
	fmt.Printf("%d kinds of difference, %d of them bugs\n", len(groups), bugs)
	return bugs
}

// write keeps a reported program, when -save says where.
func (s *session) write(name, program string) {
	if s.save == "" {
		return
	}
	err := os.WriteFile(filepath.Join(s.save, name), []byte(program), 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "difftest:", err)
	}
}

func (s *session) reportReasons() {
	reasons := make([]string, 0, len(s.reasons))
	for r := range s.reasons {
		reasons = append(reasons, r)
	}
	slices.SortFunc(reasons, func(a, b string) int {
		if s.reasons[a] != s.reasons[b] {
			return s.reasons[b] - s.reasons[a]
		}
		return strings.Compare(a, b)
	})
	for _, r := range reasons[:min(len(reasons), 25)] {
		fmt.Printf("refused, %d times: %s\n", s.reasons[r], r)
	}
}

func (s *session) counts() string {
	kinds := make([]string, 0, len(s.kinds))
	for k, n := range s.kinds {
		kinds = append(kinds, fmt.Sprintf("%d %s", n, k))
	}
	slices.SortFunc(kinds, func(a, b string) int {
		return strings.Compare(strings.SplitN(a, " ", 2)[1], strings.SplitN(b, " ", 2)[1])
	})
	return strings.Join(kinds, ", ")
}

func sides(r Result) string {
	show := func(s string) string {
		if s == "" {
			return "  (nothing)\n"
		}
		return "  " + strings.ReplaceAll(clip(s, 14), "\n", "\n  ") + "\n"
	}
	if r.Kind == refused || r.Ruby == "" && r.Kind != silent {
		return "rugaroo:\n" + show(r.Rug)
	}
	return "Ruby:\n" + show(r.Ruby) + "rugaroo:\n" + show(r.Rug)
}
