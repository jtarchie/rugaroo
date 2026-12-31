package compiler

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// memoProgram looks at the disk in each way a compile does: its own text, a require_relative,
// -I directories in order, a gem directory with its sig/, a sidecar, and a sig/ beside it.
var memoProgram = map[string]string{
	"main.rb":            "require_relative \"near\"\nrequire \"far\"\nrequire \"tok\"\nputs near(2), far(3), Tok.new.twice(4)\n",
	"near.rb":            "def near(x) = x + 1\n",
	"lib2/far.rb":        "def far(x) = x + 2\n",
	"lib1/unrelated.rb":  "def unrelated = 1\n",
	"tok-1.0/lib/tok.rb": "class Tok\n  def twice(x) = x * 2\nend\n",
	"tok-1.0/sig/a.rbs":  "class Tok\n  def twice: (Integer x) -> Integer\nend\n",
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		err := os.MkdirAll(filepath.Dir(p), 0o750)
		if err == nil {
			err = os.WriteFile(p, []byte(text), 0o600) //nolint:gosec,nolintlint // under t.TempDir()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// memoCompile compiles dir's main.rb with memo and says whether the memo answered.
func memoCompile(t *testing.T, memo *OutputMemo, dir string) (out []byte, hit bool, err error) {
	t.Helper()
	src, rerr := os.ReadFile(filepath.Join(dir, "main.rb")) //nolint:gosec // under t.TempDir()
	if rerr != nil {
		t.Fatal(rerr)
	}
	hits, misses := memo.Hits.Load(), memo.Misses.Load()
	opts := options{loadPath: []string{filepath.Join(dir, "lib1"), filepath.Join(dir, "lib2")}, gemDirs: []string{filepath.Join(dir, "tok-1.0", "lib")}, pruneGems: true}
	out, err = compile(WithOutputMemo(t.Context(), memo), os.DirFS("../.."), []Source{{Name: "main.rb", Src: src, Path: filepath.Join(dir, "main.rb")}}, &opts)
	if memo.Hits.Load()+memo.Misses.Load() != hits+misses+1 {
		t.Fatal("the compile did not ask the memo once")
	}
	return out, memo.Hits.Load() > hits, err
}

// memoFresh writes memoProgram to a new directory and compiles it twice, the second time from memo.
func memoFresh(t *testing.T, memo *OutputMemo) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, memoProgram)
	_, hit, err := memoCompile(t, memo, dir)
	if err != nil {
		t.Fatal(err)
	}
	if hit {
		t.Fatal("a program never compiled was answered: another directory's entry stands for it")
	}
	_, hit, _ = memoCompile(t, memo, dir)
	if !hit {
		t.Fatal("the same program compiled again")
	}
	return dir
}

// TestOutputMemo changes one file of a compile at a time: each must compile the program again, and the next compile answer as that one did (decision 633).
func TestOutputMemo(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]map[string]string{
		"its own text":                       {"main.rb": memoProgram["main.rb"] + "puts 1\n"},
		"a file it requires":                 {"near.rb": "def near(x) = x + 100\n"},
		"a file on -I":                       {"lib2/far.rb": "def far(x) = x + 200\n"},
		"a new file that shadows one on -I":  {"lib1/far.rb": "def far(x) = x + 300\n"},
		"a gem's file":                       {"tok-1.0/lib/tok.rb": "class Tok\n  def twice(x) = x * 22\nend\n"},
		"a gem's signature":                  {"tok-1.0/sig/a.rbs": "class Tok\n  def twice: (untyped x) -> untyped\nend\n"},
		"a new signature in the gem's sig/":  {"tok-1.0/sig/b.rbs": "class Tok\n  def thrice: (Integer x) -> Integer\nend\n"},
		"a new directory in the gem's sig/":  {"tok-1.0/sig/deep/b.rbs": "class Tok\n  def thrice: (Integer x) -> Integer\nend\n"},
		"a sig/ beside the program":          {"sig/near.rbs": "class Object\n  def near: (Integer x) -> Integer\nend\n"},
		"a sidecar signature":                {"near.rbs": "class Object\n  def near: (Integer x) -> Integer\nend\n"},
		"an rbs collection beside it":        {".gem_rbs_collection/tok/1.0/tok.rbs": "class Tok\n  def twice: (Integer x) -> Integer\nend\n"},
		"a file it requires that broke":      {"near.rb": "def near(\n"},
		"a file it requires that got a twin": {"near.rb": "require_relative \"nearer\"\ndef near(x) = nearer(x)\n", "nearer.rb": "def nearer(x) = x\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			memo := &OutputMemo{Dir: t.TempDir()} // its own, as the hits are counted
			dir := memoFresh(t, memo)
			writeTree(t, dir, change)
			out, hit, err := memoCompile(t, memo, dir)
			if hit {
				t.Fatal("answered from before the change")
			}
			again, hit, err2 := memoCompile(t, memo, dir)
			if !hit || !bytes.Equal(out, again) || (err == nil) != (err2 == nil) || err != nil && err.Error() != err2.Error() {
				t.Errorf("the second compile: hit %v, same Go %v, errors %v and %v", hit, bytes.Equal(out, again), err, err2)
			}
		})
	}
}

// TestOutputMemoOther: the changes that are not one new text.
func TestOutputMemoOther(t *testing.T) {
	memo := &OutputMemo{Dir: t.TempDir()}
	t.Run("a removed file", func(t *testing.T) {
		dir := memoFresh(t, memo)
		err := os.Remove(filepath.Join(dir, "near.rb"))
		if err != nil {
			t.Fatal(err)
		}
		_, hit, err := memoCompile(t, memo, dir)
		if hit || err == nil {
			t.Errorf("hit %v, err %v: want a compile that fails", hit, err)
		}
		writeTree(t, dir, map[string]string{"near.rb": "def near(x) = x\n"}) // the error is remembered with the look that missed the file
		_, hit, err = memoCompile(t, memo, dir)
		if hit || err != nil {
			t.Errorf("the file came back: hit %v, err %v", hit, err)
		}
	})
	t.Run("a symlink that moved", func(t *testing.T) {
		dir := memoFresh(t, memo)
		writeTree(t, dir, map[string]string{"v1.rb": "def near(x) = x\n", "v2.rb": "def near(x) = x\n"})
		link := filepath.Join(dir, "near.rb")
		for i, to := range []string{"v1.rb", "v2.rb"} {
			_ = os.Remove(link)
			err := os.Symlink(to, link)
			if err != nil {
				t.Fatal(err)
			}
			realPaths.Clear() // a process does not expect a link to move under it; another run starts without this
			_, hit, err := memoCompile(t, memo, dir)
			if hit || err != nil {
				t.Errorf("link %d: hit %v, err %v", i, hit, err)
			}
		}
	})
	t.Run("a file nothing asks for", func(t *testing.T) {
		dir := memoFresh(t, memo)
		writeTree(t, dir, map[string]string{"lib1/unrelated.rb": "def unrelated = 2\n", "notes.txt": "x"})
		if _, hit, _ := memoCompile(t, memo, dir); !hit {
			t.Error("compiled again for a file the compile never looks at")
		}
	})
	t.Run("a compile setting", func(t *testing.T) {
		dir := memoFresh(t, memo)
		other := "wrap"
		if os.Getenv("RUGAROO_INT_OVERFLOW") == other { // the suite's own mode in that lane (decision 372)
			other = "promote"
		}
		t.Setenv("RUGAROO_INT_OVERFLOW", other)
		if _, hit, _ := memoCompile(t, memo, dir); hit {
			t.Error("another int-overflow mode was answered")
		}
	})
	t.Run("another compiler", func(t *testing.T) {
		dir := memoFresh(t, memo)
		old := binaryID
		t.Cleanup(func() { binaryID = old })
		binaryID = func() string { return "another compiler" } // the binary embeds the prelude, the vendored gems and sig/gems
		if _, hit, _ := memoCompile(t, memo, dir); hit {
			t.Error("another compiler binary was answered")
		}
	})
	t.Run("a damaged entry", func(t *testing.T) {
		dir := memoFresh(t, memo)
		ents, err := os.ReadDir(memo.Dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range ents {
			p := filepath.Join(memo.Dir, e.Name())
			data, err := os.ReadFile(p) //nolint:gosec // under t.TempDir()
			if err == nil {
				err = os.WriteFile(p, data[:len(data)-20], 0o600) //nolint:gosec // under t.TempDir()
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		_, hit, err := memoCompile(t, memo, dir)
		if hit || err != nil {
			t.Errorf("hit %v, err %v", hit, err)
		}
	})
}

// TestOutputCacheByDirectory: the same main.rb in two directories, each requiring its own lib.rb, compiled the first one's for both (decision 633).
func TestOutputCacheByDirectory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	SetInferCache(true)
	defer SetInferCache(false)
	for _, name := range []string{"from_a", "from_b"} {
		dir := t.TempDir()
		src := "require_relative \"lib\"\nputs greet\n"
		writeTree(t, dir, map[string]string{"main.rb": src, "lib.rb": "def greet = \"" + name + "\"\n"})
		out, err := compile(t.Context(), os.DirFS("../.."), []Source{{Name: "main.rb", Src: []byte(src), Path: filepath.Join(dir, "main.rb")}}, &options{})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), `"`+name+`"`) {
			t.Errorf("%s's program is another directory's", name)
		}
	}
}

// TestInferCacheOfUnsavedText: a text that is on no disk (the playground's) must not start from the types of the text before it (decision 633).
func TestInferCacheOfUnsavedText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	const first, second = "def same(x) = [x]\np same(1), same(\"a\")\n", "def same(x) = [x]\np same(1)\n"
	want := compileOne(t, second)
	SetInferCache(true)
	defer SetInferCache(false)
	compileOne(t, first)
	if got := compileOne(t, second); got != want {
		t.Error("the second text compiled otherwise than it does cold")
	}
}

// diskReaders are the functions outside disk.go that look at the file system or the environment, each with why the caches' manifest does without it.
var diskReaders = map[string]string{
	// before compile(), so on a hit too: what they found is in the key as source text, directories or the boot's hash
	"boot.go:bootSources":                "before compile",
	"boot.go:lazyAutoloadPath":           "before compile",
	"boot.go:compileTraced":              "before compile",
	"traced.go:addGemOwnRequires":        "before compile",
	"traced.go:CompileTrace":             "before compile",
	"traced.go:mainRequires":             "before compile",
	"traced.go:onPath":                   "before compile",
	"traced.go:writeEntry":               "before compile; the file's name is its content's hash",
	"gemports.go:portGem":                "before compile; the directory's name is its content's hash",
	"gemports.go:writeOnce":              "before compile; the directory's name is its content's hash",
	"bundled.go:extractBundled":          "writes the binary's own files; the compile reads them through disk",
	"env.go:loadEnv":                     "in the key",
	"env.go:diagnostic":                  "turns the cache off",
	"sigoracle.go:loadGemSigSources":     "only with RUGAROO_SIG_ORACLE, which turns the cache off",
	"sigoracle.go:tellOracle":            "only with RUGAROO_SIG_ORACLE, which turns the cache off",
	"infercache.go:uncachedDebug":        "turns the cache off",
	"infercache.go:inferCachePath":       "the key itself",
	"infercache.go:binaryID":             "the key itself",
	"infercache.go:outputCachePath":      "the key itself",
	"infercache.go:goToolchain":          "the key itself",
	"infercache.go:readInferCache":       "the cache",
	"infercache.go:readOutputCache":      "the cache",
	"infercache.go:evictLRU":             "the cache",
	"storedtext.go:StoredText":           "a cache of its own, of what the compiler makes from a text alone",
	"compiler.go:realPath":               "recorded by disk.realPath, its caller during a compile",
	"gopoison.go:stdImporter":            "the standard library's export data; the key has the go command's version and GOROOT",
	"compiler.go:unsupported":            "debugging: a Go stack; turns the output cache off",
	"strflow.go:solve":                   "debugging; turns the cache off",
	"strwalk.go:strReport":               "debugging; turns the cache off",
	"strwalk.go:strReach":                "debugging; turns the cache off",
	"typegraph.go:show":                  "debugging; turns the cache off",
	"typegraph.go:checkUses":             "debugging; turns the cache off",
	"typegraph.go:dump":                  "debugging; turns the cache off",
	"untypedreport.go:emitUntypedReport": "debugging; turns the cache off",
}

// TestDiskIsTheOnlyReader: a compile that looks at the disk or the environment past disk.go would leave the manifest short, and a cached answer would stand after what it read changed (decision 633).
func TestDiskIsTheOnlyReader(t *testing.T) {
	t.Parallel()
	looks := map[string]bool{
		"os.ReadFile": true, "os.Open": true, "os.OpenFile": true, "os.Stat": true, "os.Lstat": true, "os.ReadDir": true, "os.DirFS": true, "os.Readlink": true, "os.Getwd": true,
		"os.Getenv": true, "os.LookupEnv": true, "os.Environ": true, "os.Hostname": true, "os.UserHomeDir": true, "os.Executable": true, "os.OpenRoot": true,
		"filepath.Glob": true, "filepath.Walk": true, "filepath.WalkDir": true, "filepath.EvalSymlinks": true, "exec.Command": true, "exec.CommandContext": true, "ioutil.ReadFile": true,
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	used := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "disk.go" {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			owner := name + ":"
			switch d := d.(type) {
			case *ast.FuncDecl:
				owner += d.Name.Name
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if vs, ok := s.(*ast.ValueSpec); ok {
						owner = name + ":" + vs.Names[0].Name
					}
				}
			}
			ast.Inspect(d, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok || !looks[pkg.Name+"."+sel.Sel.Name] {
					return true
				}
				used[owner] = true
				if diskReaders[owner] == "" {
					t.Errorf("%s calls %s.%s: look through Compiler.disk, or say in diskReaders why a cached answer does not depend on it", owner, pkg.Name, sel.Sel.Name)
				}
				return true
			})
		}
	}
	var stale []string
	for owner := range diskReaders {
		if !used[owner] {
			stale = append(stale, owner)
		}
	}
	slices.Sort(stale)
	for _, owner := range stale {
		t.Errorf("diskReaders lists %s, which looks at nothing", owner)
	}
}
