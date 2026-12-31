// Command rugaroo builds or runs a typed Ruby file as Go, like `go build` and `go run`, or prints the Go it compiles to.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rugaroo-ruby/rugaroo"
)

const usage = `usage: rugaroo build [-o prog] [-I dir]... [-gem dir]... [-main file | -trace [-trace-also args]... [-rubyopt opt]...] [-int-overflow raise|wrap|promote] [-regexp-compile lazy|eager] [-cgo] [-compiler gc|tinygo] [-race] [-gcflags flags] [-debug] [-pgo profile] [-profile-out file] [-work] main.rb [traced args...]
       rugaroo run [-I dir]... [-gem dir]... [-main file | -trace [-rubyopt opt]...] [-int-overflow raise|wrap|promote] [-regexp-compile lazy|eager] [-cgo] [-compiler gc|tinygo] [-race] [-gcflags flags] [-debug] [-pgo profile] [-profile-out file] [-work] main.rb [args...]
       rugaroo gen [-out dir [-module path] [-lib]] [-I dir]... [-gem dir]... [-main file | -trace [-rubyopt opt]...] [-int-overflow raise|wrap|promote] [-regexp-compile lazy|eager] [-cgo] [-compiler gc|tinygo] main.rb [traced args...] > main.go
       rugaroo test [-I dir]... [-gem dir]... [-packages=false] [-int-overflow raise|wrap|promote] [-regexp-compile lazy|eager] [-cgo] [-compiler gc|tinygo] [-race] [-gcflags flags] [-debug] [-pgo profile] [-profile-out file] [-work] [paths...] [minitest flags: -v, -s seed, -n pattern, -e pattern, -S kinds, --show-skips]
       rugaroo web [-addr 127.0.0.1:8080]
       rugaroo web -static dir -assets https://host/path/`

func main() {
	tuneGC()
	rugaroo.SetInferCache(os.Getenv("RUGAROO_NO_INFER_CACHE") == "") // the next compile of a program starts from this one's inferred types (decision 430)
	if len(os.Args) < 2 || os.Args[1] != "build" && os.Args[1] != "run" && os.Args[1] != "test" && os.Args[1] != "gen" && os.Args[1] != "web" && os.Args[1] != "stubs" {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if os.Args[1] == "test" {
		ctx, stop := notifyContext()
		code := testCmd(ctx, os.Args[2:])
		stop()
		os.Exit(code)
	}
	if os.Args[1] == "web" {
		os.Exit(webCmd(os.Args[2:]))
	}
	if os.Args[1] == "stubs" { // hidden: prelude/go/0_stubs.go for gopls (decision 154); TestPreludeGo regenerates it too
		os.Exit(stubs())
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, usage)
		fs.PrintDefaults()
	}
	var out *string
	if cmd == "build" {
		out = fs.String("o", "", "output binary (default: the file's name without .rb)")
	}
	var opts buildOpts
	if cmd == "gen" {
		fs.StringVar(&opts.out, "out", "", "write a Go module of packages to this directory instead of one file to stdout (decision 597)")
		fs.StringVar(&opts.module, "module", "", "with -out: the module's path (default: the directory's name)")
		fs.BoolFunc("lib", "with -out: a library for other Go code to import, its public Ruby methods as Go ones over plain Go types", func(string) error {
			opts.lib = true
			return os.Setenv("RUGAROO_LIBRARY", "1")
		})
	} else {
		packagesFlag(fs, &opts, false)
	}
	fs.StringVar(&opts.main, "main", "", "the file is a traced entry (the requires MRI loaded) and this is the program it runs (decisions 197, 288)")
	fs.BoolVar(&opts.trace, "trace", false, "run the program once under MRI with its args (it EXECUTES) and compile what it loaded (decision 296)")
	fs.Func("trace-also", "another `args` list to trace, space-separated: its loads join the compile, for one binary that serves several commands (repeatable)", func(a string) error {
		opts.also = append(opts.also, strings.Fields(a))
		return nil
	})
	fs.Func("rubyopt", "an MRI option for the -trace run, as the program's launcher passes it (repeatable)", func(o string) error {
		opts.rubyOpts = append(opts.rubyOpts, o)
		return nil
	})
	registerBuildFlags(fs, &opts)
	_ = fs.Parse(os.Args[2:]) // ExitOnError
	if fs.NArg() < 1 || cmd != "run" && fs.NArg() != 1 && !opts.trace {
		fs.Usage()
		os.Exit(2)
	}
	err := checkCompiler(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	file := fs.Arg(0)
	opts.args = fs.Args()[1:]
	if cmd == "gen" {
		os.Exit(gen(file, opts, os.Stdout))
	}
	ctx, stop := notifyContext() // os.Exit skips defers
	var code int
	if cmd == "build" {
		bin := *out
		if bin == "" {
			bin = strings.TrimSuffix(filepath.Base(file), ".rb")
		}
		code = build(ctx, file, bin, opts)
	} else {
		code = run(ctx, file, opts.args, opts)
	}
	stop()
	os.Exit(code)
}

// packagesFlag is -packages, of the commands that build.
func packagesFlag(fs *flag.FlagSet, opts *buildOpts, on bool) {
	fs.BoolVar(&opts.packages, "packages", on, "build the program as the packages gen -out writes instead of one file (decision 597)")
}

// registerBuildFlags defines the flags build, run, gen and test share.
func registerBuildFlags(fs *flag.FlagSet, opts *buildOpts) {
	fs.BoolVar(&opts.race, "race", false, "build with the race detector")
	fs.StringVar(&opts.gcflags, "gcflags", "", "passed to go build (e.g. -e for every error)")
	fs.BoolVar(&opts.debug, "debug", false, "keep Go's debug info (DWARF), for a debugger on the generated Go (decision 437)")
	fs.Func("pgo", "a CPU profile (pprof) of this program, passed to go build -pgo for profile-guided optimization", func(p string) (err error) {
		opts.pgo, err = pgoPath(p)
		return err
	})
	fs.StringVar(&opts.profile, "profile-out", "", "the binary records a CPU profile of its run and writes it to this file when it exits, for a later -pgo build")
	fs.BoolVar(&opts.work, "work", false, "keep the temp module (main.go, go.mod) and print its path")
	fs.Func("int-overflow", "what an Integer result past 64 bits does: `raise` (RangeError, the default), wrap or promote (to a Bignum; decision 372)", func(m string) error {
		return os.Setenv("RUGAROO_INT_OVERFLOW", m) // read per compile, as the other RUGAROO_* settings
	})
	fs.Func("regexp-compile", "when a Regexp literal compiles its pattern: `lazy`, at its first use (the default), or eager, when the program starts (decision 471)", func(m string) error {
		return os.Setenv("RUGAROO_REGEXP_COMPILE", m)
	})
	fs.Func("nil-check", "a possibly-nil value where a value is expected: a `compile` error (the default), or a runtime check that raises on nil as MRI does (decision 393)", func(m string) error {
		return os.Setenv("RUGAROO_NIL_CHECK", m)
	})
	fs.Func("union-check", "a call on a union value where a member lacks the method, or an argument member the method cannot take: a `compile` error (the default), or runtime, where that member raises NoMethodError or TypeError as MRI does (decision 542)", func(m string) error {
		return os.Setenv("RUGAROO_UNION_CHECK", m)
	})
	fs.BoolFunc("cgo", "Fiddle and FFI call C through cgo instead of purego, which is then not linked (needs a C compiler; decision 426)", func(string) error {
		return os.Setenv("RUGAROO_CGO", "1")
	})
	fs.Func("compiler", "the Go compiler that builds the output: `gc` (the default) or tinygo, experimental (needs tinygo on PATH; decision 443)", func(c string) error {
		return os.Setenv("RUGAROO_COMPILER", c)
	})
	fs.Func("I", "a directory `require` searches for your own files, as `ruby -I` (repeatable)", func(dir string) error {
		opts.loadPath = append(opts.loadPath, dir)
		return nil
	})
	fs.Func("gem", "a directory of library code the program carries, compiled as an installed gem is: only what the program reaches, leniently (repeatable; decision 406)", func(dir string) error {
		opts.gemDirs = append(opts.gemDirs, dir)
		return nil
	})
}

// notifyContext is cancelled by the first SIGINT/SIGTERM, with the signal as its cause. Installed before the compile and the go build, so the deferred cleanup of the temp module always runs; the handler stays for the process's life.
func notifyContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(context.Background())
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case sig := <-sigs:
			cancel(signalError{sig})
		case <-ctx.Done():
		}
	}()
	return ctx, func() { signal.Stop(sigs); cancel(nil) }
}

// signalError is the cancel cause of notifyContext.
type signalError struct{ sig os.Signal }

func (e signalError) Error() string { return "interrupted by " + e.sig.String() }

// interrupted is the shell's 128+signal status when ctx was cancelled by a signal, else 0.
func interrupted(ctx context.Context) int {
	var se signalError
	if errors.As(context.Cause(ctx), &se) {
		if sig, ok := se.sig.(syscall.Signal); ok {
			return 128 + int(sig)
		}
	}
	return 0
}

// gen writes the generated Go to out and warnings to stderr: the main.go that build -work keeps, without needing the go command.
func stubs() int {
	out, err := rugaroo.PreludeStubs(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	err = os.WriteFile(rugaroo.StubsPath, out, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func gen(file string, opts buildOpts, out io.Writer) int {
	src, err := os.ReadFile(file) //nolint:gosec // the user's program
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if path := os.Getenv("RUGAROO_CPUPROFILE"); path != "" { // where a slow compile spends its time (go tool pprof)
		f, perr := os.Create(path) //nolint:gosec // a path the developer named
		if perr == nil {
			_ = pprof.StartCPUProfile(f)
			defer func() { pprof.StopCPUProfile(); _ = f.Close() }()
		}
	}
	code, warnings, err := compileFile(context.Background(), file, src, opts)
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	if err == nil {
		if opts.out != "" {
			err = genModule(code, opts)
		} else {
			_, err = out.Write(code)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// genModule writes the program as a module of packages under -out, which must be new or a module gen wrote before.
func genModule(code []byte, opts buildOpts) error {
	module := opts.module
	if module == "" {
		abs, err := filepath.Abs(opts.out)
		if err != nil {
			return fmt.Errorf("-out: %w", err)
		}
		module = filepath.Base(abs)
	}
	err := clearGenerated(opts.out)
	if err != nil {
		return err
	}
	if opts.lib {
		return rugaroo.WriteLibrary(opts.out, module, code) //nolint:wrapcheck // already "rugaroo: "-prefixed
	}
	why, err := rugaroo.WritePackages(opts.out, module, code)
	if why != "" {
		fmt.Fprintln(os.Stderr, "warning:", why+"; wrote one package")
	}
	return err //nolint:wrapcheck // already "rugaroo: "-prefixed
}

const generatedMark = "// Code generated by rugaroo"

// clearGenerated removes the files an earlier gen wrote, so a renamed Ruby file leaves no stale package behind; a file of the
// user's own stays.
func clearGenerated(dir string) error {
	var old []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(p) == ".go" {
			old = append(old, p)
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, p := range old {
		var b []byte
		if err == nil {
			b, err = os.ReadFile(p) //nolint:gosec // under the user's -out
		}
		if err == nil && strings.HasPrefix(string(b), generatedMark) {
			err = os.Remove(p)
		}
	}
	if err != nil {
		return fmt.Errorf("-out: %w", err)
	}
	return nil
}

type buildOpts struct {
	out      string // gen -out: the module's directory
	module   string // gen -module
	lib      bool   // gen -lib: a library, not a program
	packages bool   // -packages: build the module gen -out writes
	suite    bool   // `rugaroo test`: a program built again and again, its tests changing (decision 636)
	race     bool
	gcflags  string
	debug    bool   // -debug: keep DWARF (decision 437)
	pgo      string // -pgo: a CPU profile's absolute path, as the temp module's go build needs
	profile  string // -profile-out: the binary writes its CPU profile here when it exits (decision 449)
	work     bool
	main     string     // -main: the file is a traced entry and this its program (decision 288)
	trace    bool       // -trace: compile what a run of the file with args loaded (decision 296)
	rubyOpts []string   // -rubyopt
	args     []string   // the program's args
	also     [][]string // -trace-also
	loadPath []string   // -I
	gemDirs  []string   // -gem
}

// compileFile is the CLI's compile: a traced entry with -main (decision 288), else a program.
func compileFile(ctx context.Context, file string, src []byte, opts buildOpts) ([]byte, []string, error) {
	if opts.trace {
		return rugaroo.CompileTrace(ctx, file, append([][]string{opts.args}, opts.also...), opts.rubyOpts, opts.loadPath...) //nolint:wrapcheck // already "rugaroo: "-prefixed
	}
	if opts.main != "" {
		return rugaroo.CompileTraced(ctx, file, src, opts.main, opts.loadPath...) //nolint:wrapcheck // already "rugaroo: "-prefixed
	}
	return rugaroo.CompileWithGemDirs(ctx, file, src, opts.gemDirs, opts.loadPath...) //nolint:wrapcheck // already "rugaroo: "-prefixed
}

func build(ctx context.Context, file, bin string, opts buildOpts) int {
	abs, err := filepath.Abs(bin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	dir, err := compile(ctx, file, abs, opts, os.Stderr)
	defer cleanup(dir, opts)
	if err != nil {
		return failed(ctx, err)
	}
	return 0
}

// failed reports err and picks the exit status: the signal's when one cancelled ctx, else 1.
func failed(ctx context.Context, err error) int {
	if code := interrupted(ctx); code != 0 {
		return code
	}
	fmt.Fprintln(os.Stderr, err)
	return 1
}

func run(ctx context.Context, file string, args []string, opts buildOpts) int {
	dir, err := compile(ctx, file, "", opts, os.Stderr)
	defer cleanup(dir, opts)
	if err != nil {
		return failed(ctx, err)
	}
	return runProg(ctx, filepath.Join(dir, "prog"), args)
}

// runProg runs a built program in the caller's cwd, as `ruby main.rb`, and returns its exit status. It outlives the child so the caller's temp dir is removed, and forwards what didn't come via the process group (kill -TERM <rugaroo>).
func runProg(ctx context.Context, bin string, args []string) int {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM) // before the check below, so no signal falls between it and the forwarder
	defer signal.Stop(sigs)
	if code := interrupted(ctx); code != 0 {
		return code
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), bin, args...) //nolint:gosec // the binary we just built; a signal is forwarded, not a kill
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	go func() {
		for sig := range sigs {
			_ = cmd.Process.Signal(sig)
		}
	}()
	err = cmd.Wait()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exitStatus(exit)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// exitStatus is the child's exit code, or 128+signal for a signaled child (the shell's convention).
func exitStatus(exit *exec.ExitError) int {
	if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return exit.ExitCode()
}

// compile builds into a fresh temp module each time: stdlib-only, so no network, and Go's content-keyed cache keeps rebuilds fast. Warnings and go build's output go to diag.
func compile(ctx context.Context, file, bin string, opts buildOpts, diag io.Writer) (string, error) {
	src, err := os.ReadFile(file) //nolint:gosec // the user's program
	if err != nil {
		return "", err //nolint:wrapcheck // the *PathError already names the file
	}
	code, warnings, err := abandonable(ctx, func() ([]byte, []string, error) {
		return compileFile(ctx, file, src, opts)
	})
	return buildModule(ctx, code, warnings, err, bin, opts, diag)
}

// abandonable returns when ctx is cancelled even while the compile runs on: it is CPU-bound Go that never checks ctx, and nothing it holds needs cleanup (the temp module comes after).
func abandonable(ctx context.Context, f func() ([]byte, []string, error)) ([]byte, []string, error) {
	type result struct {
		code     []byte
		warnings []string
		err      error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.code, r.warnings, r.err = f()
		done <- r
	}()
	select {
	case r := <-done:
		return r.code, r.warnings, r.err
	case <-ctx.Done():
		return nil, nil, fmt.Errorf("rugaroo: %w", context.Cause(ctx))
	}
}

// compileFiles builds several files as one program, as Ruby loads them into one process (decision 84).
func compileFiles(ctx context.Context, files []string, bin string, opts buildOpts, diag io.Writer) (string, error) {
	srcs := make([]rugaroo.File, 0, len(files))
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // the user's program
		if err != nil {
			return "", err //nolint:wrapcheck // the *PathError already names the file
		}
		srcs = append(srcs, rugaroo.File{Name: f, Src: src})
	}
	code, warnings, err := abandonable(ctx, func() ([]byte, []string, error) {
		return rugaroo.CompileTests(ctx, srcs, opts.gemDirs, opts.loadPath...)
	})
	return buildModule(ctx, code, warnings, err, bin, opts, diag)
}

// buildModule writes the compiled Go into a fresh module and builds it.
func buildModule(ctx context.Context, code []byte, warnings []string, err error, bin string, opts buildOpts, diag io.Writer) (string, error) {
	for _, w := range warnings {
		_, _ = fmt.Fprintln(diag, "warning:", w)
	}
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "rugaroo-")
	if err != nil {
		return "", fmt.Errorf("temp module: %w", err)
	}
	if opts.packages && opts.suite {
		opts.packages, err = rugaroo.WriteTestPackages(dir, "gen", code)
	} else if opts.packages {
		var why string
		why, err = rugaroo.WritePackages(dir, "gen", code)
		if why != "" {
			_, _ = fmt.Fprintln(diag, "warning:", why+"; built as one package")
		}
	}
	if err == nil && !opts.packages {
		err = rugaroo.WriteModule(dir)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, "main.go"), code, 0o600)
		}
	}
	if err == nil && opts.profile != "" {
		err = writeProfileGo(dir, opts.profile)
	}
	if err != nil {
		return dir, fmt.Errorf("temp module: %w", err)
	}
	if bin == "" {
		bin = filepath.Join(dir, "prog")
	}
	tool, args := "go", []string{"build", "-trimpath"}
	if os.Getenv("RUGAROO_COMPILER") == "tinygo" {
		tool = "tinygo"
		if !opts.debug {
			args = append(args, "-no-debug")
		}
	} else {
		if opts.race {
			args = append(args, "-race")
		}
		args = append(args, buildFlags(opts)...)
	}
	cmd := exec.CommandContext(ctx, tool, append(args, "-o", bin, ".")...) //nolint:gosec // flags are the user's own
	cmd.Dir = dir
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) } // go build stops its compilers on SIGINT; a kill would orphan them
	cmd.WaitDelay = 10 * time.Second
	// The user's go.work and GOFLAGS belong to their projects, not this module.
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	if os.Getenv("GOGC") == "" {
		cmd.Env = append(cmd.Env, "GOGC="+buildGOGC(len(code)))
	}
	cmd.Stdout, cmd.Stderr = diag, diag
	if errors.Is(cmd.Err, exec.ErrNotFound) {
		return dir, fmt.Errorf("rugaroo needs the %s command on PATH to build", tool)
	}
	err = cmd.Run()
	if err != nil {
		return dir, fmt.Errorf("%s build: %w", tool, err)
	}
	return dir, nil
}

// hugeProgram is the size of generated Go past which the Go compiler's memory matters more than its CPU: rubocop's is 90 MB,
// a Sinatra app's 14.
const hugeProgram = 40 << 20

// buildGOGC is the GOGC of the go build of a program of size bytes. Half the Go compiler's CPU on a large generated program is its
// collector: at 400 a build takes 22-30% less CPU for about half again the memory. On rubocop that is 40 GB instead of 23, and no
// less time (decisions 240, 515).
func buildGOGC(size int) string {
	if size > hugeProgram {
		return "100"
	}
	return "400"
}

// checkCompiler refuses the go build flags TinyGo lacks before the compile, not as a build error after it (decision 443).
func checkCompiler(opts buildOpts) error {
	if c := os.Getenv("RUGAROO_COMPILER"); c != "" && c != "gc" && c != "tinygo" {
		return fmt.Errorf("rugaroo: -compiler: %q is not gc or tinygo", c)
	}
	if os.Getenv("RUGAROO_COMPILER") != "tinygo" {
		return nil
	}
	switch {
	case opts.race:
		return errors.New("rugaroo: -race is a gc flag; -compiler tinygo has no race detector")
	case opts.gcflags != "":
		return errors.New("rugaroo: -gcflags is a gc flag; -compiler tinygo has no equivalent")
	case opts.pgo != "":
		return errors.New("rugaroo: -pgo is a gc flag; -compiler tinygo has no equivalent")
	case opts.profile != "":
		return errors.New("rugaroo: -profile-out records a profile for -pgo, a gc flag; -compiler tinygo has no equivalent")
	}
	return nil
}

// buildFlags drops DWARF unless -debug (decision 437); go build keeps only the last matching -gcflags, so plain user flags join the default.
func buildFlags(opts buildOpts) []string {
	var args []string
	gc := opts.gcflags
	if opts.packages && opts.suite && gc == "" { // most of a suite's time is its build, and not inlining halves the Go compiler's (decision 636)
		gc = "-l"
	}
	plain := gc == "" || strings.HasPrefix(gc, "-") // no package pattern
	all := ""                                       // go build gives plain flags to the package it is asked for alone
	if opts.packages {
		all = "gen/...="
	}
	if !opts.debug {
		args = append(args, "-ldflags=-w")
		if plain {
			gc = strings.TrimSpace("-dwarf=false " + gc)
		} else {
			args = append(args, "-gcflags="+all+"-dwarf=false")
		}
	}
	if gc != "" {
		if plain {
			gc = all + gc
		}
		args = append(args, "-gcflags="+gc)
	}
	if opts.pgo != "" {
		args = append(args, "-pgo="+opts.pgo)
	}
	return args
}

// pgoPath is -pgo's profile by absolute path (the temp module's go build runs elsewhere), checked readable before the compile.
func pgoPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err //nolint:wrapcheck // names the path
	}
	f, err := os.Open(abs) //nolint:gosec // the user's own profile
	if err != nil {
		return "", err //nolint:wrapcheck // the *PathError names the path
	}
	return abs, f.Close() //nolint:wrapcheck // a close of a file only opened
}

// writeProfileGo adds the profiler to the package the runtime is in: main, or internal/rt, whose names are exported.
func writeProfileGo(dir, path string) error {
	text, rt := string(profileGo(path)), filepath.Join(dir, "internal", "rt")
	_, err := os.Stat(rt)
	if err == nil {
		dir = rt
		text = strings.NewReplacer("package main", "package rt", "rbProfileStop", "RbProfileStop").Replace(text)
	}
	return os.WriteFile(filepath.Join(dir, "a_profile.go"), []byte(text), 0o600) //nolint:wrapcheck // the *PathError names the file
}

// profileGo is the temp module's second file under -profile-out: CPU profiling from the package's first variable
// initializer to rbFinish (decision 449); named to sort before main.go, since Go initializes variables in file order.
func profileGo(path string) []byte {
	return []byte(`package main

import (
	"os"
	"runtime/pprof"
)

// A package variable of the file that sorts first, not an init function: Go initializes every package variable
// (a program's eager Regexp literals among them) before any init runs, and the profile should hold that work.
var _ = func() bool {
	f, err := os.Create(` + strconv.Quote(path) + `)
	if err != nil {
		panic(err)
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		panic(err)
	}
	rbProfileStop = func() {
		pprof.StopCPUProfile()
		_ = f.Close()
	}
	return true
}()
`)
}

func cleanup(dir string, opts buildOpts) {
	if dir == "" {
		return
	}
	if opts.work {
		fmt.Fprintln(os.Stderr, "WORK="+dir)
		return
	}
	_ = os.RemoveAll(dir) //nolint:gosec // dir is our MkdirTemp
}

// tuneGC trades memory for compile speed: the collector was 38% of brew's generation CPU at GOGC=100, and cuba's CPU
// halves at 400 for twice the peak (225 → 490 MB); a 4 GiB soft limit tightens it again on the largest programs
// (decision 240). GOGC and GOMEMLIMIT in the environment win.
func tuneGC() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(400)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(4 << 30)
	}
}
