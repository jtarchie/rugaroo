package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fake stands in for rugaroo: the program it "builds" is Ruby's own, with each act(:word) made to do that word.
const fake = `#!/bin/sh
line=$(grep -n 'act(:refused)' main.rb | head -1 | cut -d: -f1)
if [ -n "$line" ]; then echo "rugaroo: main.rb:$line: not supported" >&2; exit 1; fi
if grep -q 'act(:broken)' main.rb; then echo "# gen" >&2; echo "./main.rb:1: undefined: x" >&2; exit 1; fi
near=0
if grep -q 'act(:needed)' main.rb; then near=1; fi
sed -e 's/act(:wrong)/1/' -e 's/act(:raise)/raise("no")/' -e 's/act(:crash)/exit!(2)/' -e 's/act(:hang)/sleep/' -e "s/act(:near)/$near/" main.rb > prog.rb
printf '#!/bin/sh\nexec "%s" --disable-gems -W0 prog.rb\n' "$(ruby -e 'print RbConfig.ruby')" > prog
chmod +x prog
`

const act = "def act(x) = 0"

func fakeRunner(t *testing.T) *runner {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "rugaroo")
	err := os.WriteFile(bin, []byte(fake), 0o700) //nolint:gosec // a program
	if err != nil {
		t.Fatal(err)
	}
	r := &runner{rugaroo: bin, timeout: 2 * time.Second}
	err = r.setup(t.Context(), t.TempDir(), "../../.mri-version")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestOutcomes: each row of the table of outcomes, all in one program, so those that end it are taken out in turn.
func TestOutcomes(t *testing.T) {
	t.Parallel()
	want := []struct {
		body string
		kind Kind
	}{
		{"p 1", same},
		{"p act(:wrong)", silent},
		{"p 1\nact(:raise)\np 2", raised},
		{"raise 'a' if act(:wrong) == 0\np 1", silent}, // only Ruby raises
		{"raise 'a' if act(:wrong) == 0\nInteger('a')", otherErr},
		{"raise act(:wrong).to_s", message},
		{"p act(:crash)", crash},
		{"p act(:refused)", refused},
		{"p act(:hang)", hang},
		{"p act(:broken)", broken},
		{"loop { }", unusable},
		{"p Object.new", unusable},
		{"p rand", unusable},
		{"p )", unusable},
		{"p 2", same},
	}
	cases := make([]Case, len(want))
	for i, w := range want {
		cases[i] = Case{Decl: act, Body: w.body}
	}
	for i, r := range fakeRunner(t).run(t.Context(), cases) {
		if r.Kind != want[i].kind || r.Body != want[i].body {
			t.Errorf("%q: %s, want %s (Ruby %q, rugaroo %q)", want[i].body, r.Kind, want[i].kind, r.Ruby, r.Rug)
		}
	}
}

// TestShrink: statements that do not matter go, and so do the other cases, but for the one the difference needs.
func TestShrink(t *testing.T) {
	t.Parallel()
	r := fakeRunner(t)
	c := treeCase("x", act, []stmt{line("a = 1"), {"2.times do", []stmt{line("p a"), line("p act(:near)")}, "end"}, line("p 3")})
	program := []Case{{Body: "p 5"}, {Body: "p 6"}, c, {Decl: act, Body: "act(:needed)"}, {Body: "p 7"}}
	found := r.run(t.Context(), program)[2]
	g := &group{Result: found, program: program}
	r.shrink(t.Context(), g)
	if g.Kind != silent || g.alone || g.once || g.Body != "p act(:near)\n" || !strings.Contains(g.Program, "act(:needed)") || strings.Contains(g.Program, "p 6") {
		t.Errorf("got %+v", g)
	}
}

// TestSameSeed: a seed's programs are the same every time, and use only the methods listed.
func TestSameSeed(t *testing.T) {
	t.Parallel()
	methods := parseMethods(methodsText)
	areas, err := allAreas(methods, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		text := func() string {
			var out strings.Builder
			for _, c := range (generator{7, areas, methods, 40}).program(i) {
				out.WriteString(c.Decl + c.Body)
			}
			return out.String()
		}
		if a := text(); a != text() || a == "" {
			t.Fatalf("program %d differs between two runs of one seed", i)
		}
	}
	for area := range methods {
		if area != "enum" && area != "object" && area != "comparable" && !slices.Contains([]string{"array", "hash", "set", "string", "integer", "float", "range", "struct"}, area) {
			t.Errorf("methods.txt: no receiver for [%s]", area)
		}
	}
}

// TestKnownDifferences: each file of known differences can be read.
func TestKnownDifferences(t *testing.T) {
	t.Parallel()
	_, err := readKnown("../../testdata/difftest/known")
	if err != nil {
		t.Fatal(err)
	}
}

// TestKnownBesideOwnNil: a known difference is found beside a nil both print, and covers nothing else.
func TestKnownBesideOwnNil(t *testing.T) {
	t.Parallel()
	list, err := readKnown("../../testdata/difftest/known")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(k *known) bool { return k.file == "gaps_are_zero.rb" })
	for _, c := range []struct {
		ruby, rug string
		want      bool
	}{
		{"[]\n[nil]\n", "[]\n[0]\n", true},
		{"nil\n[nil, 3]\n[nil]\n", "nil\n[0, 3]\n[nil]\n", true},
		{"nil\n[nil, 3]\n", "nil\n[0, 4]\n", false},
		{"[nil]\n", "[nil]\n", false},
	} {
		got := list[i].explains(Result{Case: Case{Body: "x = (r[(1..4)] = [])"}, Ruby: c.ruby, Rug: c.rug})
		if got != c.want {
			t.Errorf("%q, %q: %v", c.ruby, c.rug, got)
		}
	}
}

// TestPrograms runs testdata/difftest, small programs difftest found that once differed, under the real compiler.
func TestPrograms(t *testing.T) {
	t.Parallel()
	programs, err := readCases("../../testdata/difftest")
	if err != nil {
		t.Fatal(err)
	}
	r := &runner{timeout: time.Minute}
	err = r.setup(t.Context(), t.TempDir(), "../../.mri-version")
	if err != nil {
		t.Fatal(err)
	}
	for _, cases := range programs {
		t.Run(cases[0].Key, func(t *testing.T) {
			t.Parallel()
			for _, res := range r.runFile(t.Context(), cases) {
				if res.Kind != same {
					t.Errorf("%s: %s\n%s", res.Kind, res.Key, sides(res))
				}
			}
		})
	}
}

func TestTwoRunsHaveTwoCaches(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "go-build")
	a, b := &runner{cache: dir}, &runner{cache: dir}
	for _, r := range []*runner{a, b} {
		err := r.takeCache()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.lock.Close() })
	}
	if a.cache != dir || b.cache != dir+"-2" {
		t.Errorf("caches %s and %s", a.cache, b.cache)
	}
}
