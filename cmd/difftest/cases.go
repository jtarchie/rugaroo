package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

//go:embed features.rb
var featuresText string

var features = parseCases("features.rb", featuresText)

// parseCases reads a file of cases: each starts at `# case: name`, and what is before a `# run` line in it is at the
// top level. A file with no such line is one case, run as it is.
func parseCases(name, text string) []Case {
	parts := strings.Split("\n"+text, "\n# case: ")
	if len(parts) == 1 {
		return []Case{{Key: name, Body: text}}
	}
	cases := make([]Case, 0, len(parts)-1)
	for _, p := range parts[1:] {
		title, body, _ := strings.Cut(p, "\n")
		c := Case{Key: title, Body: strings.TrimSpace(body)}
		if decl, run, ok := strings.Cut(c.Body, "\n# run\n"); ok {
			c.Decl, c.Body = decl, run
		}
		cases = append(cases, c)
	}
	return cases
}

// readCases reads the .rb files of a directory, or one file. Each file is a program.
func readCases(path string) ([][]Case, error) {
	files := []string{path}
	if !strings.HasSuffix(path, ".rb") {
		files, _ = filepath.Glob(filepath.Join(path, "*.rb")) // the pattern is well formed
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s: no .rb files", path)
	}
	programs := make([][]Case, 0, len(files))
	for _, f := range files {
		text, err := os.ReadFile(f) //nolint:gosec // the user's own files
		if err != nil {
			return nil, err //nolint:wrapcheck // the *PathError names the file
		}
		programs = append(programs, parseCases(filepath.Base(f), string(text)))
	}
	return programs, nil
}

// known is a difference that is meant, or already filed. Its file is a program that shows it, headed by
//
//	# ruby: a regular expression for a part of what Ruby prints
//	# rugaroo: what rugaroo prints there ($1 is the first group)
//	# when: a regular expression the case's own text must match
//	# why: a decision or issue number, and the reason
//
// A difference is known only if that replacement, made at one or more of the places it fits, explains all of it.
type known struct {
	file, rug, why string
	ruby, when     *regexp.Regexp
	cases          []Case
	hits           int
}

var knownHead = regexp.MustCompile(`\A# ruby: (.+)\n# rugaroo: (.*)\n# when: (.+)\n# why: (.*\d.*)\n`)

func readKnown(dir string) ([]*known, error) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.rb")) // the pattern is well formed
	list := make([]*known, 0, len(files))
	for _, f := range files {
		text, err := os.ReadFile(f) //nolint:gosec // the repo's own files
		if err != nil {
			return nil, err //nolint:wrapcheck // the *PathError names the file
		}
		m := knownHead.FindStringSubmatch(string(text))
		if m == nil {
			return nil, fmt.Errorf("%s: it must start with the lines `# ruby:`, `# rugaroo:`, `# when:` and `# why:`, the last with a decision or issue number", f)
		}
		k := &known{file: filepath.Base(f), rug: m[2], why: m[4], cases: parseCases(filepath.Base(f), string(text))}
		k.ruby, err = regexp.Compile("(?m)" + m[1])
		if err == nil {
			k.when, err = regexp.Compile("(?m)" + m[3])
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		list = append(list, k)
	}
	return list, nil
}

func (k *known) explains(r Result) bool {
	return r.Ruby != r.Rug && k.when.MatchString(r.Decl+"\n"+r.Body) && k.turns(r.Ruby, r.Rug, k.ruby.FindAllStringSubmatchIndex(r.Ruby, -1), 0)
}

// turns reports whether replacing some of places, the matches in ruby from at on, makes rug of it: Ruby may print a nil
// of its own beside the one that is known.
func (k *known) turns(ruby, rug string, places [][]int, at int) bool {
	if len(places) == 0 {
		return ruby[at:] == rug
	}
	m := places[0]
	before := ruby[at:m[0]]
	if !strings.HasPrefix(rug, before) {
		return false
	}
	rest := rug[len(before):]
	instead := string(k.ruby.ExpandString(nil, k.rug, ruby, m))
	if strings.HasPrefix(rest, instead) && k.turns(ruby, rest[len(instead):], places[1:], m[1]) {
		return true
	}
	as := ruby[m[0]:m[1]]
	return strings.HasPrefix(rest, as) && k.turns(ruby, rest[len(as):], places[1:], m[1])
}
