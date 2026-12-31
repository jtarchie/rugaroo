// Package rugaroo compiles a typed subset of Ruby to Go.
package rugaroo

import (
	"bytes"
	"context"
	"embed"
	"encoding/gob"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rugaroo-ruby/rugaroo/internal/boot"
	"github.com/rugaroo-ruby/rugaroo/internal/compiler"
	"github.com/rugaroo-ruby/rugaroo/internal/layout"
)

// Prelude holds prelude.rb, its require_relatives, prelude/go/*.go (pure-Go helpers embedded directly; see loadPreludeGo), and
// the vendored gems' lib files (vendored/<name>/, mirrored from the gems/<name> submodules by scripts/vendor-gems so the
// module proxy has them; pure Ruby compiled as user code when required: vendoredLibs, decision 328).
// gemports/<gem>/ holds the files rugaroo puts in place of an installed gem's (decision 608).
// The character class leaves out prelude/go/0_stubs.go, the generated type-checking stubs (decision 154): helper files
// must start with a letter.
//
//go:embed prelude.rb prelude/*.rb prelude/go/[a-z]*.go prelude/go/[a-z]*.h vendored/*/*.rb vendored/*/*/*.rb vendored/*/*/*/*.rb vendored/prism gemports
var Prelude embed.FS

// GemSigs holds vendored `.rbs` signatures for the gems rugaroo compiles
// (decision 160), under sig/gems/<gem>/. A gem program (one that requires a
// gem, so its load phase runs under MRI at compile time, decision 161) reads
// them to type the gem's otherwise-unannotated classes. sig/collection.zip is ruby/gem_rbs_collection's, for the gems
// rugaroo has none for (decision 651; scripts/vendor-rbs-collection writes it).
//
//go:embed sig/gems/*/*.rbs sig/collection.zip
var GemSigs embed.FS

// GoVersion is the go directive for the module generated code builds in. 1.27 is the first Go whose Unicode tables are
// MRI 4.0's (17; decision 620).
const GoVersion = "1.27.0"

//go:embed go.sum
var goSum string

// GoMod is the go.mod generated code builds in: the runtime modules a program may import (regexp2 for patterns RE2
// cannot match, decision 242; purego for Fiddle, decision 326; go-yaml for YAML, decision 376; x/text for case mapping,
// normalization and legacy encodings, decision 380; wazero for prism.wasm, decision 427); Go loads one only when main.go imports it.
const GoMod = "module gen\n\ngo " + GoVersion + "\n\nrequire (\n\tgithub.com/dlclark/regexp2 " + regexp2Version + "\n\tgithub.com/ebitengine/purego " + puregoVersion + "\n\tgithub.com/goccy/go-yaml " + goYAMLVersion + "\n\tgithub.com/tetratelabs/wazero " + wazeroVersion + "\n\tgolang.org/x/sys " + xSysVersion + "\n\tgolang.org/x/text " + xTextVersion + "\n)\n"

// regexp2Version, puregoVersion, goYAMLVersion, xTextVersion, wazeroVersion and xSysVersion (wazero's dependency) are the
// pins GoMod and GoSum derive from; TestGoModMatchesRepo holds them to go.mod.
const (
	regexp2Version = "v1.12.0"
	puregoVersion  = "v0.11.3"
	goYAMLVersion  = "v1.19.2"
	xTextVersion   = "v0.45.0"
	wazeroVersion  = "v1.12.0"
	xSysVersion    = "v0.51.0"
)

// GoSum is go.sum for GoMod: its modules' lines from rugaroo's own.
func GoSum() string {
	var b strings.Builder
	for line := range strings.Lines(goSum) {
		for _, mod := range []string{"github.com/dlclark/regexp2 " + regexp2Version, "github.com/ebitengine/purego " + puregoVersion, "github.com/goccy/go-yaml " + goYAMLVersion, "github.com/tetratelabs/wazero " + wazeroVersion, "golang.org/x/sys " + xSysVersion, "golang.org/x/text " + xTextVersion} {
			if strings.HasPrefix(line, mod+" ") || strings.HasPrefix(line, mod+"/go.mod ") {
				b.WriteString(line)
			}
		}
	}
	return b.String()
}

// WriteModule writes GoMod and GoSum into dir.
func WriteModule(dir string) error {
	err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(GoMod), 0o600)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "go.sum"), []byte(GoSum()), 0o600)
	}
	if err != nil {
		return fmt.Errorf("generated module: %w", err)
	}
	return nil
}

// Compile transpiles the Ruby source of mainName (with the embedded prelude)
// into a single Go file. loadPath is `ruby -I`'s: directories a `require`
// searches for the program's own files.
func Compile(ctx context.Context, mainName string, src []byte, loadPath ...string) ([]byte, []string, error) {
	out, warnings, err := compiler.CompileWithWarnings(ctx, Prelude, mainName, src, loadPath...)
	if err != nil {
		return nil, warnings, fmt.Errorf("rugaroo: %w", err)
	}
	return out, warnings, nil
}

// CompileTraced compiles an entry file listing the requires MRI loaded (decision 197), then the program's main file
// (the CLI's -main, decision 288). The -I dirs are gem dirs.
func CompileTraced(ctx context.Context, entryName string, src []byte, main string, loadPath ...string) ([]byte, []string, error) {
	srcs := []compiler.Source{{Name: filepath.Base(entryName), Src: src, Path: entryName}}
	out, warnings, err := compiler.CompileTraced(ctx, Prelude, GemSigs, srcs, main, loadPath...)
	if err != nil {
		return nil, warnings, fmt.Errorf("rugaroo: %w", err)
	}
	return out, warnings, nil
}

// CompileTrace runs main under MRI once per args in runs (rubyOpts first) and compiles what those runs loaded
// (decision 296).
func CompileTrace(ctx context.Context, main string, runs [][]string, rubyOpts []string, loadPath ...string) ([]byte, []string, error) {
	out, warnings, err := compiler.CompileTrace(ctx, Prelude, GemSigs, main, runs, rubyOpts, loadPath...)
	if err != nil {
		return nil, warnings, fmt.Errorf("rugaroo: %w", err)
	}
	return out, warnings, nil
}

// CompileWithGems is Compile for the CLI: a require only an installed gem answers is looked up under MRI and the program compiled with the gem (decision 173); a program without one never starts Ruby.
func CompileWithGems(ctx context.Context, mainName string, src []byte, loadPath ...string) ([]byte, []string, error) {
	return CompileWithGemDirs(ctx, mainName, src, nil, loadPath...)
}

// CompileWithGemDirs is CompileWithGems with directories compiled as gems the program carries (`rugaroo build -gem dir`, decision 406).
func CompileWithGemDirs(ctx context.Context, mainName string, src []byte, gemDirs []string, loadPath ...string) ([]byte, []string, error) {
	srcs := []compiler.Source{{Name: filepath.Base(mainName), Src: src, Path: mainName}}
	out, warnings, err := compiler.CompileWithGemDirs(ctx, Prelude, GemSigs, srcs, gemDirs, loadPath...)
	if err != nil {
		return nil, warnings, fmt.Errorf("rugaroo: %w", err)
	}
	return out, warnings, nil
}

// File is one Ruby source file of a multi-file program.
type File struct {
	Name string // as given, relative to where the program runs: it is what messages and failure locations show
	Src  []byte
}

// CompileFiles transpiles several Ruby files into one Go program, as Ruby
// loads them into one process: in order, each file's top level running
// before the next's (decision 84).
func CompileFiles(ctx context.Context, files []File, loadPath ...string) ([]byte, []string, error) {
	srcs := make([]compiler.Source, len(files))
	for i, f := range files {
		srcs[i] = compiler.Source{Name: f.Name, Src: f.Src}
	}
	out, warnings, err := compiler.CompileFilesWithWarnings(ctx, Prelude, srcs, loadPath...)
	if err != nil {
		return nil, warnings, fmt.Errorf("rugaroo: %w", err)
	}
	return out, warnings, nil
}

// CompileTests is CompileFiles for `rugaroo test`: with the gems the files require, as CompileWithGemDirs finds a program's (decision 636).
func CompileTests(ctx context.Context, files []File, gemDirs []string, loadPath ...string) ([]byte, []string, error) {
	srcs := make([]compiler.Source, len(files))
	for i, f := range files {
		srcs[i] = compiler.Source{Name: f.Name, Src: f.Src}
	}
	out, warnings, err := compiler.CompileTestsWithGemDirs(ctx, Prelude, GemSigs, srcs, gemDirs, loadPath...)
	if err != nil {
		return nil, warnings, fmt.Errorf("rugaroo: %w", err)
	}
	return out, warnings, nil
}

// SetGemfile names the Gemfile gems are looked up through when BUNDLE_GEMFILE is unset and the program's own directory has none.
func SetGemfile(path string) { boot.Gemfile = path }

// CompileTestsSkippingWithGems is CompileTestsSkipping for a suite that requires installed gems: a require only a gem
// answers is looked up under MRI from dir (its Gemfile, when it has one), as CompileWithGems does for a program.
func CompileTestsSkippingWithGems(ctx context.Context, files []File, seed *Inference, dir string) ([]byte, []string, []SkippedTest, error) {
	srcs := make([]compiler.Source, len(files))
	for i, f := range files {
		srcs[i] = compiler.Source{Name: f.Name, Src: f.Src}
	}
	out, warnings, skipped, err := compiler.CompileTestsSkippingWithGems(ctx, Prelude, GemSigs, srcs, seed, dir)
	if err != nil {
		return nil, warnings, skipped, fmt.Errorf("rugaroo: %w", err)
	}
	return out, warnings, skipped, nil
}

// SkippedTest is a test method CompileTestsSkipping could not compile and turned into a skip.
type SkippedTest = compiler.SkippedTest

// Inference carries parameter types inferred from use (docs/design.md
// decision 146) between compiles of nearly the same sources.
type Inference = compiler.Inference

// NewInference is an empty Inference for CompileTestsSkipping.
func NewInference() *Inference { return compiler.NewInference() }

// OutputMemo answers a test suite's compiles of programs nothing changed for (decision 633).
type OutputMemo = compiler.OutputMemo

// WithOutputMemo is ctx for compiles that m may answer.
func WithOutputMemo(ctx context.Context, m *OutputMemo) context.Context {
	return compiler.WithOutputMemo(ctx, m)
}

// SetInferCache turns on the on-disk inference cache (decision 430) for this process.
func SetInferCache(on bool) { compiler.SetInferCache(on) }

// CompileTestsSkipping is CompileFiles for running what a test suite can: each test_ method (an `it` included) that fails to compile becomes a minitest skip carrying the error instead of failing the build.
// seed, when not nil, carries inferred parameter types to the next call for the same sources, which then starts from them.
func CompileTestsSkipping(ctx context.Context, files []File, seed *Inference) ([]byte, []string, []SkippedTest, error) {
	srcs := make([]compiler.Source, len(files))
	for i, f := range files {
		srcs[i] = compiler.Source{Name: f.Name, Src: f.Src}
	}
	out, warnings, skipped, err := compiler.CompileTestsSkipping(ctx, Prelude, srcs, seed)
	if err != nil {
		return nil, warnings, skipped, fmt.Errorf("rugaroo: %w", err)
	}
	return out, warnings, skipped, nil
}

// ErrSinglePackage is Packages' error for a program it could only lay out as package main.
var ErrSinglePackage = layout.ErrSinglePackage

// Packages splits what Compile returned into a module's files by path (decision 597): the runtime in internal/rt, a package per
// gem and Ruby namespace, and package main, a Go file per Ruby file. The code is Compile's; only names that cross packages
// change. With ErrSinglePackage the files are still a whole program, in one package.
func Packages(code []byte, module string) (map[string][]byte, error) {
	core, err := layout.CoreFiles(Prelude)
	if err != nil {
		return nil, fmt.Errorf("rugaroo: %w", err)
	}
	files, err := layout.Split(code, module, core)
	if err != nil {
		return files, fmt.Errorf("rugaroo: %w", err)
	}
	return files, nil
}

// WritePackages writes Packages' files and go.mod and go.sum under dir, and returns why the program is one package, if it is.
func WritePackages(dir, module string, code []byte) (string, error) {
	files, err := Packages(code, module)
	return writePackages(dir, module, files, err)
}

// WriteTestPackages is WritePackages for `rugaroo test`, whose unchanged suite must not be laid out again: the files of one text are
// kept in the user cache directory (decision 636). It reports false, with nothing written, for a program that cannot be split.
func WriteTestPackages(dir, module string, code []byte) (bool, error) {
	stored, err := compiler.StoredText("packages "+module, code, func() ([]byte, error) {
		var files map[string][]byte // nil: one package
		core, err := layout.CoreFiles(Prelude)
		if err == nil {
			files, err = layout.SplitPackages(code, module, core)
		}
		if err != nil && !errors.Is(err, layout.ErrSinglePackage) {
			return nil, fmt.Errorf("rugaroo: %w", err)
		}
		var b bytes.Buffer
		err = gob.NewEncoder(&b).Encode(files)
		return b.Bytes(), err
	})
	if err != nil {
		return false, err //nolint:wrapcheck // already "rugaroo: "-prefixed
	}
	var files map[string][]byte
	err = gob.NewDecoder(bytes.NewReader(stored)).Decode(&files)
	if err != nil {
		return false, fmt.Errorf("rugaroo: the stored packages: %w", err)
	}
	if len(files) == 0 {
		return false, nil
	}
	_, err = writePackages(dir, module, files, nil)
	return true, err
}

// WriteLibrary is WritePackages for code compiled with RUGAROO_LIBRARY set: a module other Go code imports, its public
// methods over plain Go types and the generated packages under internal/.
func WriteLibrary(dir, module string, code []byte) error {
	core, err := layout.CoreFiles(Prelude)
	if err != nil {
		return fmt.Errorf("rugaroo: %w", err)
	}
	files, err := layout.Library(code, module, core)
	if err != nil {
		return fmt.Errorf("rugaroo: %w", err)
	}
	_, err = writePackages(dir, module, files, nil)
	return err
}

func writePackages(dir, module string, files map[string][]byte, err error) (string, error) {
	why := ""
	if err != nil {
		if files == nil {
			return "", err
		}
		why = err.Error()
	}
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		err = os.MkdirAll(filepath.Dir(p), 0o750)
		if err == nil {
			err = os.WriteFile(p, text, 0o600)
		}
		if err != nil {
			return why, fmt.Errorf("rugaroo: %w", err)
		}
	}
	err = WriteModule(dir)
	if err != nil {
		return why, err
	}
	mod := strings.Replace(GoMod, "module gen\n", "module "+module+"\n", 1)
	err = os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o600)
	if err != nil {
		return why, fmt.Errorf("rugaroo: %w", err)
	}
	return why, nil
}
