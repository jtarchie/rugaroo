package main

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// group is the differences with one method and kind of result.
type group struct {
	Result

	program []Case // the program it was found in
	number  int    // that program's number
	count   int    // how many cases showed it
	alone   bool   // Program shows it without any other case
	once    bool   // it did not differ again, so Program is only what it was found in
	Program string // the smallest program found
}

// shrink makes a group's case as small as it can: first the case alone, else with the fewest others it needs, then the
// case itself. What is reported was run again at the end, by itself.
func (r *runner) shrink(ctx context.Context, g *group) {
	var others []Case
	if !r.differs(ctx, g, g.Case, nil) {
		others = r.needed(ctx, g)
	}
	first := g.Case
	for range 25 {
		next, ok := r.smallerCase(ctx, g, others)
		if !ok {
			break
		}
		g.Case = next
	}
	last := r.run(ctx, append([]Case{g.Case}, others...))[0]
	if !g.matches(last) { // it only differed beside the other candidates
		g.Case = first
		last = r.run(ctx, append([]Case{first}, others...))[0]
	}
	if g.once = !g.matches(last); !g.once {
		g.Result = last
	}
	cases := map[int]Case{0: g.Case}
	for i, c := range others {
		cases[i+1] = c
	}
	g.alone = len(others) == 0
	g.Program = render(cases, g.alone)
}

// matches says r shows what g was filed under, and not something else the smaller case ran into.
func (g *group) matches(r Result) bool {
	_, want := splitError(g.Ruby)
	_, got := splitError(r.Ruby)
	return r.Kind == g.Kind && want == got
}

func (r *runner) differs(ctx context.Context, g *group, c Case, others []Case) bool {
	return g.matches(r.run(ctx, append([]Case{c}, others...))[0])
}

// smallerCase tries every one-step reduction, all in one program, since building is the slow part.
func (r *runner) smallerCase(ctx context.Context, g *group, others []Case) (Case, bool) {
	if g.smaller == nil {
		return Case{}, false
	}
	seen := []string{g.Body + g.Decl}
	candidates := slices.DeleteFunc(g.smaller(), func(c Case) bool {
		text := c.Body + c.Decl
		dup := slices.Contains(seen, text)
		seen = append(seen, text)
		return dup
	})
	candidates = candidates[:min(len(candidates), 40)]
	results := r.run(ctx, append(slices.Clone(candidates), others...))
	for _, c := range results[:len(candidates)] {
		if g.matches(c) {
			return c.Case, true
		}
	}
	return Case{}, false
}

// needed is the fewest other cases of the program, taking out halves, then quarters and so on, that still show it.
func (r *runner) needed(ctx context.Context, g *group) []Case {
	others := slices.DeleteFunc(slices.Clone(g.program), func(c Case) bool { return c.Body == g.Body && c.Decl == g.Decl })
	if !r.differs(ctx, g, g.Case, others) {
		return nil // not seen again at all; the report says so
	}
	for size := (len(others) + 1) / 2; size > 0; size /= 2 {
		for i := 0; i < len(others); {
			fewer := slices.Delete(slices.Clone(others), i, min(i+size, len(others)))
			if r.differs(ctx, g, g.Case, fewer) {
				others = fewer
			} else {
				i += size
			}
		}
	}
	return others
}

var digits = regexp.MustCompile(`\d+`)

// shape is the program with its numbers left out.
func (g *group) shape() string { return digits.ReplaceAllString(g.Program, "0") }

// note is what a reader must know about the program shown.
func (g *group) note(verbose bool) string {
	switch {
	case g.Program == "" && (verbose || g.Kind.bug()):
		return "; not made smaller: out of time (-shrink)"
	case g.once:
		return "; it did not differ again"
	case !g.alone:
		return "; it needs the other cases shown"
	case strings.Count(g.Program, "\n") > 15:
		return "; every smaller step tried agrees with Ruby"
	}
	return ""
}
