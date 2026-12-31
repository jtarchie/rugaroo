package main

import (
	"strings"
	"testing"
)

const recording = baselineHead + specCommit + `

== core/a 6
skip	A#x#is not built
fail	A#x#is wrong
flaky	A#x#races
error	A#x#twice

== core/b 2
`

func parsed(t *testing.T) baseline {
	t.Helper()
	b, commit, err := parseBaseline(strings.NewReader(recording))
	if err != nil || commit != specCommit {
		t.Fatalf("parse: %v, commit %q", err, commit)
	}
	return b
}

func ran(name string, lines ...string) *result {
	return &result{name: name, examples: examplesOf(strings.Join(lines, "\n"))}
}

func TestBaselineCheck(t *testing.T) {
	good := []string{
		"A::x#test_0009_works = 0.00 s = .", "A#x#test_0001_is not built = 0.00 s = S", "A#x#test_0002_is wrong = 0.01 s = F",
		"A#x#test_0003_races = 0.00 s = .", "A#x#test_0004_twice = 0.00 s = E", "A#x#test_0005_twice = 0.00 s = .",
	}
	with := func(i int, line string) []string {
		out := append([]string{}, good...)
		out[i] = line
		return out
	}
	for _, c := range []struct {
		name         string
		first, again []string
		bad          bool
		want         string
	}{
		{"same", good, nil, false, "0 regressed, 0 newly passing"},
		{"another outcome for a known one", with(1, "A#x#test_0001_is not built = 0.00 s = F"), nil, false, "0 regressed, 0 newly passing"},
		{"regressed", with(0, "A::x#test_0001_works = 0.00 s = F"), with(0, "A::x#test_0001_works = 0.00 s = F"), true, "REGRESSED core/a: fail\tA::x#works"},
		{"passes when run again", with(0, "A::x#test_0001_works = 0.00 s = F"), good, false, "0 regressed"},
		{"the second of two with one name", with(5, "A#x#test_0005_twice = 0.00 s = E"), with(5, "A#x#test_0005_twice = 0.00 s = E"), true, "REGRESSED core/a: error\tA#x#twice"},
		{"flaky", with(3, "A#x#test_0003_races = 0.00 s = E"), nil, false, "0 regressed, 0 newly passing"},
		{"gone", good[1:], good[1:], true, "1 of 6 examples no longer run"},
		{"newly passing", with(2, "A#x#test_0002_is wrong = 0.01 s = ."), nil, false, "newly passing core/a: fail\tA#x#is wrong"},
	} {
		var out strings.Builder
		bad := parsed(t).check([]*result{ran("core/a", c.first...)}, func(*result) *result { return ran("core/a", c.again...) }, &out)
		if bad != c.bad || !strings.Contains(out.String(), c.want) {
			t.Errorf("%s: bad=%v, want %v and %q in:\n%s", c.name, bad, c.bad, c.want, out.String())
		}
	}
	// a program without results is a regression where there is a baseline, and bad as ever where there is none
	for _, name := range []string{"core/b", "core/new"} {
		var out strings.Builder
		broken := &result{name: name, fatal: "compile: no"}
		if !parsed(t).check([]*result{broken}, func(r *result) *result { return r }, &out) {
			t.Errorf("%s with no results passed:\n%s", name, out.String())
		}
	}
	var out strings.Builder
	if parsed(t).check([]*result{ran("core/new", "N#test_0001_x = 0.00 s = F")}, nil, &out) {
		t.Errorf("a directory without a baseline failed:\n%s", out.String())
	}
}

// A file that did not compile when recorded hid its examples: running them for the first time is no regression, but a loss beside them is.
func TestCompareFreedFile(t *testing.T) {
	was := &recorded{total: 3, known: []example{{"core/a/x_spec.rb", "fatal"}, {"A#wrong", "fail"}}}
	freed := []example{{"A#wrong", "fail"}, {"X#one", "error"}, {"X#two", "skip"}}
	for _, c := range []struct {
		name string
		now  *recorded
		bad  int
	}{
		{"its examples", &recorded{total: 5, known: freed}, 0},
		{"more than it can hold", &recorded{total: 5, known: append([]example{{"A#passed", "fail"}}, freed...)}, 3},
		{"another file stops compiling", &recorded{total: 6, known: append([]example{{"core/a/y_spec.rb", "fatal"}}, freed...)}, 3},
		{"still does not compile", &recorded{total: 5, known: append([]example{{"core/a/x_spec.rb", "fatal"}}, freed...)}, 2},
	} {
		regressed, _ := compare(was, c.now)
		if len(regressed) != c.bad {
			t.Errorf("%s: %d regressed, want %d: %v", c.name, len(regressed), c.bad, regressed)
		}
	}
}

func TestBaselineRecord(t *testing.T) {
	b := parsed(t)
	b.record([]*result{ran("core/a", "A#x#test_0001_races = 0.00 s = E", "A#x#test_0002_new = 0.00 s = F", "A#x#test_0003_ok = 0.00 s = .")})
	var out strings.Builder
	err := b.write(&out)
	if err != nil {
		t.Fatal(err)
	}
	want := baselineHead + specCommit + "\n\n== core/a 3\nfail\tA#x#new\nflaky\tA#x#races\n\n== core/b 2\n"
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

// A thread's exception report between a test's name and its result leaves the result alone on its line.
func TestExamplesOfSplitLine(t *testing.T) {
	got := examplesOf("D#test_0001_a = #<Thread:1> terminated\nboom\n0.10 s = F\nD#test_0002_b = 0.00 s = .")
	want := []example{{"D#a", "fail"}, {"D#b", "pass"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
}
