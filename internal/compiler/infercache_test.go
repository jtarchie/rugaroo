package compiler

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/boot"
)

// TestInferCache: a hit must equal a cold compile byte for byte, and an edited input must compile cold (decision 430).
func TestInferCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // os.UserCacheDir: the cache lands here, not in the developer's
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("RUGAROO_NO_OUTPUT_CACHE", "1") // the inference layer under it (TestOutputCache has the other)
	dir := t.TempDir()
	main := filepath.Join(dir, "main.rb")
	// never's parameter is a key no solve types: before decision 510 a hit met it and ran the solves again
	src := "def twice(x) = x * 2\n\ndef never(y) = y.to_s\n\ndef shout(word, times)\n  word.upcase * times\nend\n\nputs twice(21)\nputs shout(\"hi\", 3)\n"
	run := func(on bool) ([]byte, int) {
		t.Helper()
		SetInferCache(on)
		defer SetInferCache(false)
		data, err := os.ReadFile(main) //nolint:gosec // under t.TempDir()
		if err != nil {
			t.Fatal(err)
		}
		n := 0 // compile passes: one is a hit, a cold one adds the rounds
		out, err := compile(context.Background(), os.DirFS("../.."), []Source{{Name: main, Src: data, Path: main}}, &options{testHook: func() { n++ }})
		if err != nil {
			t.Fatal(err)
		}
		return out, n
	}
	write := func(s string) {
		t.Helper()
		err := os.WriteFile(main, []byte(s), 0o600) //nolint:gosec,nolintlint // under t.TempDir(); gosec flags it or not by what else the package holds
		if err != nil {
			t.Fatal(err)
		}
	}
	write(src)
	ref, cold := run(false)
	miss, _ := run(true)
	hit, warm := run(true)
	if !bytes.Equal(ref, miss) || !bytes.Equal(ref, hit) {
		t.Fatal("a cached compile differs from a cold one")
	}
	if warm != 1 || cold < 3 {
		t.Errorf("a hit ran %d compile passes, cold %d: want 1 (no solve) and the rounds", warm, cold)
	}
	write("# edited\n" + src)
	ref2, _ := run(false)
	edited, n := run(true)
	if !bytes.Equal(ref2, edited) {
		t.Fatal("a compile after an edit differs from a cold one")
	}
	if n != cold {
		t.Errorf("after an edit %d compile passes, cold %d: the stale cache was used", n, cold)
	}
}

// TestRefineReplay: a hit applies the cold compile's refineIvars record instead of the dry-runs, output byte for byte the cold one (decision 433).
func TestRefineReplay(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("RUGAROO_NO_OUTPUT_CACHE", "1")
	dir := t.TempDir()
	main := filepath.Join(dir, "main.rb")
	src := "class Bag\n  def initialize\n    @items = []\n  end\n\n  def add(x)\n    @items << x\n    self\n  end\n\n  def total = @items.sum\nend\n\ndef twice(x) = x * 2\n\nputs Bag.new.add(twice(1)).add(3).total\n"
	err := os.WriteFile(main, []byte(src), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	run := func(on bool) ([]byte, *options) {
		t.Helper()
		SetInferCache(on)
		defer SetInferCache(false)
		opts := &options{}
		out, err := compile(context.Background(), os.DirFS("../.."), []Source{{Name: main, Src: []byte(src), Path: main}}, opts)
		if err != nil {
			t.Fatal(err)
		}
		return out, opts
	}
	ref, _ := run(false)
	miss, mopts := run(true)
	if mopts.refineOut["lazy"] == nil {
		t.Fatal("the cold compile recorded no refineIvars outcome: the program has no candidate")
	}
	hit, hopts := run(true)
	if !bytes.Equal(ref, miss) || !bytes.Equal(ref, hit) {
		t.Fatal("a cached compile differs from a cold one")
	}
	if hopts.refineIn["lazy"] == nil || hopts.refineOut["lazy"] != hopts.refineIn["lazy"] {
		t.Error("the hit did not replay the record")
	}
}

// TestInferCacheBranches: a boot branch is keyed by which arms ran, not how often (cuba's net/protocol.rb ran its else once, then twice), and an unread one not at all (decision 510).
func TestInferCacheBranches(t *testing.T) {
	read := boot.BranchInfo{Loc: boot.Loc{File: "/x.rb", Line: 2}, Col: 3, Kind: "if", Then: 1}
	other := boot.BranchInfo{Loc: boot.Loc{File: "/x.rb", Line: 9}, Col: 1, Kind: "if", Else: 1}
	c := &Compiler{}
	c.branchReads = map[string]string{}
	c.indexBootBranches([]boot.BranchInfo{read, other})
	if _, ok := c.bootTook(&File{Name: "/x.rb", path: "/x.rb", lines: []int{0, 10}}, parser.Location{StartOffset: 13}, false); !ok {
		t.Fatal("the branch at /x.rb:2:3 was not found")
	}
	m := &boot.Manifest{Branches: []boot.BranchInfo{read, other}}
	cf := inferCacheFile{Boot: bootHash(&options{boot: m}), Branches: c.branchReads}
	if len(cf.Branches) != 1 {
		t.Fatalf("reads %v: want the one branch asked about", cf.Branches)
	}
	with := func(then, els, oelse int) *options {
		r, o := read, other
		r.Then, r.Else, o.Else = then, els, oelse
		return &options{boot: &boot.Manifest{Branches: []boot.BranchInfo{r, o}}}
	}
	if ch := cf.changed(with(2, 0, 1)); len(ch) != 0 {
		t.Errorf("a count that changed and nothing else: changed %q", ch)
	}
	if ch := cf.changed(with(1, 0, 0)); len(ch) != 0 {
		t.Errorf("a branch the compile never read: changed %q", ch)
	}
	if ch := cf.changed(with(1, 1, 1)); len(ch) == 0 {
		t.Error("the read branch ran its other arm too, and the cache did not see it")
	}
}

// TestOutputCache: a hit returns the stored Go and warnings without compiling; an edited source, another compiler or RUGAROO_NO_OUTPUT_CACHE compiles (decision 510).
func TestOutputCache(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("RUGAROO_NO_OUTPUT_CACHE", "")
	dir := t.TempDir()
	main := filepath.Join(dir, "main.rb")
	src := "def twice(x) = x * 2\n\ndef never(y) = y.to_s\n\nputs twice(21)\n"
	write := func(s string) {
		t.Helper()
		err := os.WriteFile(main, []byte(s), 0o600) //nolint:gosec,nolintlint // under t.TempDir()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func() ([]byte, []string, int) {
		t.Helper()
		SetInferCache(true)
		defer SetInferCache(false)
		data, err := os.ReadFile(main) //nolint:gosec // under t.TempDir()
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		opts := &options{testHook: func() { n++ }}
		out, err := compile(context.Background(), os.DirFS("../.."), []Source{{Name: main, Src: data, Path: main}}, opts)
		if err != nil {
			t.Fatal(err)
		}
		return out, opts.warnings, n
	}
	write(src)
	cold, coldWarn, _ := run()
	if len(coldWarn) == 0 {
		t.Fatal("the program warns of nothing: the replay of warnings goes unchecked")
	}
	hit, hitWarn, n := run()
	if n != 0 || !bytes.Equal(cold, hit) || !slices.Equal(coldWarn, hitWarn) {
		t.Fatalf("a hit ran %d compile passes (want 0), same Go %v, warnings %q vs %q", n, bytes.Equal(cold, hit), hitWarn, coldWarn)
	}
	write("# edited\n" + src)
	if _, _, n := run(); n == 0 {
		t.Error("an edited source was answered from the cache")
	}
	t.Setenv("RUGAROO_NO_OUTPUT_CACHE", "1")
	if _, _, n := run(); n == 0 {
		t.Error("RUGAROO_NO_OUTPUT_CACHE=1 was answered from the cache")
	}
	t.Setenv("RUGAROO_NO_OUTPUT_CACHE", "")
	old := binaryID
	t.Cleanup(func() { binaryID = old })
	binaryID = func() string { return "another compiler" }
	if _, _, n := run(); n == 0 {
		t.Error("another compiler binary was answered from the cache")
	}
}

// TestEvictLRU: past the cap the least recently used entries go, the one just written stays, and a dead writer's temp file is swept (decision 510).
func TestEvictLRU(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	put := func(name string, age time.Duration) string {
		t.Helper()
		p := filepath.Join(dir, name)
		err := os.WriteFile(p, make([]byte, 100), 0o600) //nolint:gosec,nolintlint // under t.TempDir()
		if err != nil {
			t.Fatal(err)
		}
		err = os.Chtimes(p, now.Add(-age), now.Add(-age))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldest, old, recent, kept := put("a.go", 4*time.Hour), put("b.go", 3*time.Hour), put("c.go", time.Hour), put("d.go", 5*time.Hour)
	dead := put("entry-1", 2*time.Hour)
	evictLRU(dir, 250, kept)
	for p, want := range map[string]bool{oldest: false, old: false, recent: true, kept: true, dead: false} {
		_, err := os.Stat(p)
		if (err == nil) != want {
			t.Errorf("%s: kept %v, want %v", filepath.Base(p), err == nil, want)
		}
	}
}
