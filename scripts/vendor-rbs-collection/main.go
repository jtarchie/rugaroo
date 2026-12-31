// vendor-rbs-collection writes sig/collection.zip: ruby/gem_rbs_collection's signatures, at one commit, for the gems
// listed in tested, which the compiler embeds (decision 651). Comment lines are blanked, not dropped, so a line number still names the original's.
// Run from the repo root: go -C scripts/vendor-rbs-collection run . [commit]; without one, the pinned commit again.
package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	repo   = "https://github.com/ruby/gem_rbs_collection"
	pinned = "4c79a6c51162eb00619eaed6fa65241c0f1c421e" // 2026-12-28
	out    = "../../sig/collection.zip"
)

// tested are the signatures a program in examples/ compiles with and still equals MRI. The others are left out: written
// for a type checker, they may not compile. Add one with the example that proves it.
var tested = []string{
	"kramdown/2.5",        // 123
	"rack/3.2",            // 115, 116, 145, 147
	"rack-protection/4.2", // 145
	"rack-session/2.1",    // 145
	"redis-client/0.31",   // 144, 146
	"sidekiq/8.1",         // 146
}

var comment = regexp.MustCompile(`(?m)^[ \t]*#.*$`)

func main() {
	log.SetFlags(0)
	commit := pinned
	if len(os.Args) > 1 {
		commit = os.Args[1]
	}
	dir, err := os.MkdirTemp("", "rbs-collection")
	check(err)
	defer func() { _ = os.RemoveAll(dir) }()
	for _, args := range [][]string{{"init", "-q"}, {"fetch", "-q", "--depth=1", repo, commit}, {"checkout", "-q", "FETCH_HEAD"}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec // a commit the caller names
		cmd.Stderr = os.Stderr
		check(cmd.Run())
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	w.RegisterCompressor(zip.Deflate, func(o io.Writer) (io.WriteCloser, error) { return flate.NewWriter(o, flate.BestCompression) })
	check(w.SetComment(commit))
	n := 0
	add := func(name, path string, blank bool) {
		data, err := os.ReadFile(path) //nolint:gosec // a file of the checkout
		check(err)
		if blank {
			data = comment.ReplaceAll(data, nil)
		}
		f, err := w.Create(name) // no time of its own, so the same commit gives the same bytes
		check(err)
		_, err = f.Write(data)
		check(err)
		n++
	}
	add("LICENSE", filepath.Join(dir, "LICENSE"), false)
	gems := filepath.Join(dir, "gems")
	root, err := filepath.EvalSymlinks(gems)
	check(err)
	for _, gem := range tested {
		files := n
		check(filepath.WalkDir(filepath.Join(gems, gem), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && strings.HasPrefix(d.Name(), "_") { // _test: its own checks
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".rbs") {
				return nil
			}
			real, err := filepath.EvalSymlinks(path) // some are links to another version's file
			if err != nil {
				return err
			}
			if !strings.HasPrefix(real, root) {
				return fmt.Errorf("%s links outside the collection", path)
			}
			rel, err := filepath.Rel(gems, path)
			check(err)
			add(filepath.ToSlash(rel), path, true)
			return nil
		}))
		if n == files {
			log.Fatalf("no signatures for %s", gem)
		}
	}
	check(w.Close())
	check(os.WriteFile(out, buf.Bytes(), 0o644)) //nolint:gosec // a source file
	fmt.Printf("sig/collection.zip: %d files, %d bytes, %s\n", n, buf.Len(), commit)
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
