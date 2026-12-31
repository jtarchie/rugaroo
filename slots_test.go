package rugaroo

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// slots hands out -parallel's places, the test that took longest last time first (decision 633). testing lets parallel tests in as the
// scheduler wakes them, so a program of a minute could start last and hold the run alone; TestMain lets them all in and each waits here.
type slots struct {
	mu      sync.Mutex
	free    int
	queue   []*waiter
	last    map[string]float64 // seconds, by test
	took    map[string]float64 // this run's
	running map[string]time.Time
}

type waiter struct {
	name string
	in   chan struct{}
}

var testSlots = &slots{last: map[string]float64{}, took: map[string]float64{}, running: map[string]time.Time{}}

// slot takes one of -parallel's places until the test ends. It goes after every t.Parallel(), except in a test whose subtests take their own (TestSlots).
func slot(t *testing.T) {
	t.Helper()
	name := t.Name()
	testSlots.take(name)
	start := time.Now()
	t.Cleanup(func() {
		timed("test", name, time.Since(start))
		testSlots.leave(name, time.Since(start))
	})
}

func (s *slots) take(name string) {
	w := &waiter{name, make(chan struct{})}
	s.mu.Lock()
	s.queue = append(s.queue, w)
	s.next()
	s.mu.Unlock()
	<-w.in
}

func (s *slots) leave(name string, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.took[name] = d.Seconds()
	delete(s.running, name)
	s.free++
	s.next()
}

// next lets the longest waiting tests in, first come first served among equals.
func (s *slots) next() {
	for s.free > 0 && len(s.queue) > 0 {
		i := 0
		for j, w := range s.queue {
			if s.last[w.name] > s.last[s.queue[i].name] {
				i = j
			}
		}
		w := s.queue[i]
		s.queue = slices.Delete(s.queue, i, i+1)
		s.free--
		s.running[w.name] = time.Now()
		close(w.in)
	}
}

// slotTimes is where the last run's times are kept: they only order the next one, so one file does for every checkout.
func slotTimes() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "rugaroo-test", "times.json")
}

// openSlots takes -parallel over from testing and reads the recorded times. It also names the running tests shortly before -timeout, as testing's own report then lists every waiting test too.
func openSlots() {
	flag.Parse()
	if flag.Lookup("test.fuzz").Value.String() != "" { // there -parallel is how many workers fuzz
		testSlots.free = 1
		return
	}
	parallel := flag.Lookup("test.parallel")
	n, err := strconv.Atoi(parallel.Value.String())
	if err != nil {
		panic(err)
	}
	testSlots.free = n
	err = parallel.Value.Set("1000000")
	if err != nil {
		panic(err)
	}
	data, err := os.ReadFile(slotTimes())
	if err == nil {
		_ = json.Unmarshal(data, &testSlots.last) // no times: first come, first served
	}
	limit, err := time.ParseDuration(flag.Lookup("test.timeout").Value.String())
	if err == nil && limit > 0 {
		time.AfterFunc(limit-limit/100, func() { testSlots.report(os.Stderr) })
	}
}

// shuffleTests is -shuffle=on unless the command says: a test must not lean on the one before it. testing prints the seed, which -shuffle=SEED repeats.
func shuffleTests() {
	given := false
	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "test.shuffle" })
	if given {
		return
	}
	err := flag.Set("test.shuffle", "on")
	if err != nil {
		panic(err)
	}
}

func (s *slots) report(w io.Writer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = fmt.Fprintf(w, "close to -timeout, %d tests wait and these run:\n", len(s.queue))
	for _, name := range slices.SortedFunc(maps.Keys(s.running), func(a, b string) int { return s.running[a].Compare(s.running[b]) }) {
		_, _ = fmt.Fprintf(w, "\t%s (%s)\n", name, time.Since(s.running[name]).Round(time.Second))
	}
}

// closeSlots records this run's times. A run the memo answered is no measure of the next one that compiles, so a time only fades, each test's alike.
func closeSlots() {
	s := testSlots
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.took) == 0 {
		return
	}
	for name, d := range s.took {
		s.last[name] = max(d, 0.9*s.last[name])
	}
	data, err := json.Marshal(s.last)
	if err == nil {
		_ = writeCacheFile(slotTimes(), data) // only the order is lost
	}
}

// TestSlots: the longest go first, never more at once than there are places, and every parallel test takes one.
func TestSlots(t *testing.T) {
	t.Parallel()
	slot(t)
	s := &slots{last: map[string]float64{"slow": 9, "middling": 5}, took: map[string]float64{}, running: map[string]time.Time{}}
	order := make(chan string, 4)
	var wg sync.WaitGroup
	for _, name := range []string{"unknown", "middling", "slow"} {
		wg.Go(func() {
			s.take(name)
			order <- name
			s.leave(name, 0)
		})
	}
	for waiting := 0; waiting < 3; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		waiting = len(s.queue)
		s.mu.Unlock()
	}
	s.mu.Lock()
	s.free = 1
	s.next()
	s.mu.Unlock()
	wg.Wait()
	if got := []string{<-order, <-order, <-order}; !slices.Equal(got, []string{"slow", "middling", "unknown"}) {
		t.Errorf("order %v", got)
	}

	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				for _, pos := range slotless(fn.Body) {
					t.Errorf("%s: a test calls slot(t) after its t.Parallel(), unless its subtests do: without it -parallel does not hold the test back, and with both a test waits for subtests that wait for its place", fset.Position(pos))
				}
			}
		}
	}
}

// slotless is where body calls t.Parallel() with neither a slot nor subtests that take one, or with both.
func slotless(body *ast.BlockStmt) []token.Pos {
	var out []token.Pos
	var parallel token.Pos
	takes, nested := false, false
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			inner := slotless(n.Body)
			out = append(out, inner...)
			nested = nested || calls(n.Body, "slot")
			return false
		case *ast.CallExpr:
			switch callee(n) {
			case "t.Parallel":
				parallel = n.Pos()
			case "slot":
				takes = true
			}
		}
		return true
	})
	if parallel.IsValid() && takes == nested {
		out = append(out, parallel)
	}
	return out
}

func calls(body ast.Node, name string) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		found = found || ok && callee(c) == name
		return !found
	})
	return found
}

func callee(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		if x, ok := f.X.(*ast.Ident); ok {
			return x.Name + "." + f.Sel.Name
		}
	}
	return ""
}
