package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/rugaroo"
)

// testCmd is Ruby's `minitest` command: one program, one run, one report, because Ruby loads every test file into one process (decision 80).
func testCmd(ctx context.Context, argv []string) int {
	opts, rest, err := testBuildFlags(argv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	files, flags, err := expandTestArgs(rest)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "rugaroo test: no test files (test_*.rb, *_test.rb, spec_*.rb, *_spec.rb)")
		return 1
	}
	opts.suite = true
	opts.loadPath = append(opts.loadPath, "test", "lib", ".") // `minitest` puts them on $LOAD_PATH
	useGemfile()
	if opts.profile != "" || opts.pgo != "" || os.Getenv("RUGAROO_COMPILER") == "tinygo" { // a program built to run fast, or by a compiler without Go's build cache
		opts.packages = false
	}
	const stable = "RUGAROO_STABLE_GEMS" // a gem's Go that names no class of the program's is not built again with it
	if opts.packages && os.Getenv(stable) == "" {
		_ = os.Setenv(stable, "1")
	}
	dir, err := compileFiles(ctx, files, "", opts, os.Stderr)
	_ = os.Unsetenv(stable) // the tests see the environment they would under ruby
	defer cleanup(dir, opts)
	if err != nil {
		return failed(ctx, err)
	}
	return runProg(ctx, filepath.Join(dir, "prog"), flags)
}

// useGemfile lets the suite's gems be the versions of the directory's Gemfile, as `bundle exec minitest` has them: a program's own
// directory is where run and build look, and a suite's files are in test/.
func useGemfile() {
	p, err := filepath.Abs("Gemfile")
	if err == nil && exists(p) {
		rugaroo.SetGemfile(p)
	}
}

// testFlagSet is what `rugaroo test` takes besides minitest's flags.
func testFlagSet(opts *buildOpts) *flag.FlagSet {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	registerBuildFlags(fs, opts)
	packagesFlag(fs, opts, true)
	return fs
}

// testBuildFlags takes rugaroo's flags out of argv, wherever they stand and in every form the flag package reads (-x v, --x=v), and
// returns the rest: minitest's own never share a name with one (TestFlagsNotMinitests).
func testBuildFlags(argv []string) (buildOpts, []string, error) {
	var opts buildOpts
	var rest []string
	fs := testFlagSet(&opts)
	for len(argv) > 0 {
		a := argv[0]
		argv = argv[1:]
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		f := fs.Lookup(name)
		switch {
		case strings.HasPrefix(a, "-I") && a != "-I" && !strings.HasPrefix(a, "-I="): // -Idir, as ruby's
			f, value, hasValue = fs.Lookup("I"), a[2:], true
		case !strings.HasPrefix(a, "-") || f == nil:
			rest = append(rest, a)
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !hasValue && ok && b.IsBoolFlag() {
			value, hasValue = "true", true
		}
		if !hasValue {
			if len(argv) == 0 {
				return opts, nil, fmt.Errorf("rugaroo test: -%s needs a value", f.Name)
			}
			value, argv = argv[0], argv[1:]
		}
		err := f.Value.Set(value)
		if err != nil {
			return opts, nil, fmt.Errorf("rugaroo test: -%s: %w", f.Name, err)
		}
	}
	return opts, rest, checkCompiler(opts)
}

// expandTestArgs splits args into test files and program flags, as
// minitest's PathExpander#process_args does. With no path, it is "test".
func expandTestArgs(args []string) ([]string, []string, error) {
	var files, excluded, flags []string
	sawPath := false
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "-") && a != "-" && exists(a[1:]):
			sawPath = true
			ex, err := expandTestPath(a[1:])
			if err != nil {
				return nil, nil, err
			}
			excluded = append(excluded, ex...)
		case !strings.HasPrefix(a, "-") && exists(a):
			sawPath = true
			in, err := expandTestPath(a)
			if err != nil {
				return nil, nil, err
			}
			files = append(files, in...)
		default:
			flags = append(flags, a)
		}
	}
	if !sawPath && exists("test") {
		in, err := expandTestPath("test")
		if err != nil {
			return nil, nil, err
		}
		files = in
	}
	var out []string
	for _, f := range files {
		if !slices.Contains(excluded, f) && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out, flags, nil
}

// expandTestPath is a file as given, or a directory's test files, recursively and sorted (Ruby's Dir[] sorts).
func expandTestPath(p string) ([]string, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, err //nolint:wrapcheck // *PathError names the path
	}
	if !info.IsDir() {
		return []string{p}, nil
	}
	var out []string
	walk := func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		for _, pat := range []string{"test_*.rb", "*_test.rb", "spec_*.rb", "*_spec.rb"} {
			if ok, _ := filepath.Match(pat, d.Name()); ok {
				out = append(out, path)
				break
			}
		}
		return nil
	}
	err = filepath.WalkDir(p, walk)
	if err != nil {
		return nil, fmt.Errorf("rugaroo test: %w", err)
	}
	slices.Sort(out)
	return out, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
