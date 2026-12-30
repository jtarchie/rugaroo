package layout

import (
	"bytes"
	"cmp"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	classRE   = regexp.MustCompile(`(?m)^( *)(?:class|module) ([A-Z][\w:]*)( *<)?`)
	requireRE = regexp.MustCompile(`(?m)^require_relative "(.+)"$`)
)

// CoreFiles maps the Go name of each class and module prelude/*.rb declares to the file that defines it. Several files may
// reopen one: its own is the one that gives the superclass, else the one named after its top-level name, else the first
// prelude.rb requires. The generated text cannot say it: IOError has no method, so no //line names exception.rb.
func CoreFiles(prelude fs.FS) (map[string]string, error) {
	names, err := fs.Glob(prelude, "prelude/*.rb")
	if err != nil {
		return nil, fmt.Errorf("layout: %w", err)
	}
	load, err := fs.ReadFile(prelude, "prelude.rb")
	if err != nil {
		return nil, fmt.Errorf("layout: %w", err)
	}
	order := map[string]int{}
	for i, m := range requireRE.FindAllSubmatch(load, -1) {
		order[string(m[1])+".rb"] = i - len(load) // before the files prelude.rb leaves to a require
	}
	type claim struct {
		file string
		rank int
	}
	best := map[string]claim{}
	for _, name := range names { // sorted, so a tie goes to the first
		src, err := fs.ReadFile(prelude, name)
		if err != nil {
			return nil, fmt.Errorf("layout: %w", err)
		}
		type open struct {
			indent int
			name   string
		}
		var in []open
		for _, m := range classRE.FindAllSubmatch(src, -1) {
			for len(in) > 0 && in[len(in)-1].indent >= len(m[1]) {
				in = in[:len(in)-1]
			}
			c := strings.ReplaceAll(string(m[2]), "::", "_")
			if len(in) > 0 {
				c = in[len(in)-1].name + "_" + c
			}
			in = append(in, open{len(m[1]), c})
			stem := strings.ReplaceAll(strings.TrimSuffix(path.Base(name), ".rb"), "_", "")
			k := claim{name, order[name]}
			if m[3] == nil {
				k.rank += 1 << 40
			}
			if !strings.EqualFold(stem, root(c)) {
				k.rank += 1 << 30
			}
			if b, ok := best[c]; !ok || k.rank < b.rank {
				best[c] = k
			}
		}
	}
	files := make(map[string]string, len(best))
	for c, k := range best {
		files[c] = k.file
	}
	return files, nil
}

// coreFiles puts what the compiler wrote for the prelude's classes in their files. It carries no //line of its own, so
// collect gave it the file of whatever stands before it: the last prelude/go helpers, for the types. What no class owns
// (rb_main, the dispatchers) has no file. A file only ever changes for another of the prelude's: the packages do not.
func (s *splitter) coreFiles() {
	written := false // the hand-written Go comes first and keeps the file it inherits
	for _, d := range s.decls {
		n := d.name()
		written = written || d.isType() && (s.core[n] != "" || strings.HasPrefix(n, "super_"))
		stale := d.ownLine && s.staleLine(d)
		if !written || n == "main" || d.ownLine && !stale || d.owner == "" && !isPrelude(d.file) {
			continue
		}
		if stale {
			gap := s.src[d.start:d.pos]
			m := lineRE.FindAllIndex(gap, -1)
			d.start, d.ownLine = d.start+m[len(m)-1][1], false
		}
		d.file = cmp.Or(s.from[d.owner], s.coreFile(n))
	}
}

// staleLine reports that the //line above d was a pruned declaration's: d's own stands right on top of it.
func (s *splitter) staleLine(d *decl) bool {
	gap := s.src[d.start:d.pos]
	m := lineRE.FindAllIndex(gap, -1)
	return m != nil && bytes.Contains(gap[m[len(m)-1][1]:], []byte("\n\n"))
}

// coreFile is the file of the prelude class a name is made from: Foo, FooI, Foo_Bar, NewFoo, super_Foo_.
func (s *splitter) coreFile(n string) string {
	for _, p := range append([]string{""}, classPrefixes...) {
		rest, ok := strings.CutPrefix(n, p)
		if !ok {
			continue
		}
		for _, c := range slices.Backward(prefixes(rest)) {
			if f := cmp.Or(s.core[c], s.core[strings.TrimSuffix(c, "I")]); f != "" {
				return f
			}
		}
	}
	return ""
}
