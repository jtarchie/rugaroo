# Command line

`rugaroo` is shaped like the `go` command. Flags go before the Ruby file;
anything after the file is passed to the program. Tiers are as in
[support.md](support.md).

| Command | Tier | What it does |
|---|---|---|
| `rugaroo run [flags] main.rb [args...]` | stable | Compile, build and run; exits with the program's status. |
| `rugaroo build [flags] [-o prog] main.rb` | stable | Write a binary (default: the file's name without `.rb`). |
| `rugaroo gen [flags] main.rb > main.go` | stable | Print the generated Go. Needs no `go` command. |
| `rugaroo gen -out dir [-module path] main.rb` | experimental | Write a Go module instead of one file: a package per gem and Ruby namespace, a Go file per Ruby file ([decision 597](decisions/597.md)). |
| `rugaroo gen -lib -out dir -module path lib.rb` | experimental | Write a Go library: other Go code imports your public Ruby methods, with plain Go types and exceptions as `error`. |
| `rugaroo test [flags] [paths...] [minitest flags]` | stable | Compile minitest files into one binary and run it. |
| `rugaroo web [-addr host:port]` | experimental | A local playground: Ruby in, Go out, a Run button. |
| `rugaroo web -static dir -assets URL` | experimental | Write the same playground as static files that compile in the browser. |

## Build flags

For `run`, `build` and `gen`. `test` takes them too, before or after the paths and minitest's own flags, except the ones a row gives to
other commands and `-trace`, `-trace-also`, `-rubyopt` and `-main`.

| Flag | Tier | What it does |
|---|---|---|
| `-o prog` | stable | `build` only: the output binary. |
| `-out dir` | experimental | `gen` only: write a module of packages to this directory. Files an earlier `gen` wrote there are replaced; yours stay. |
| `-module path` | experimental | With `-out`: the module's path, such as `example.com/shop` (default: the directory's name). |
| `-lib` | experimental | With `-out`: a library for Go code to import instead of a program. |
| `-packages` | experimental | `build`, `run` and `test`: build the packages `gen -out` writes instead of one file. `test` does unless you say `-packages=false` ([see below](#rugaroo-test)). |
| `-I dir` | stable | A directory `require` searches for your own files, as `ruby -I`. Repeatable. |
| `-gem dir` | experimental | A directory of library code the program carries (a framework's runtime, a vendored gem), compiled as an installed gem is: only what the program reaches, leniently, its `sig/` beside a `lib/` read. `-I` is for your own code, compiled whole and strictly. Repeatable ([decision 406](decisions/406.md)). |
| `-int-overflow mode` | stable (`raise`, `wrap`), experimental (`promote`) | What an Integer result past 64 bits does: `raise` a `RangeError` (the default), `wrap` around as two's complement, or `promote` to a Bignum as MRI does. A `# int_overflow: mode` line in a file does the same for the arithmetic written in that file, whatever the flag says (decision 381). |
| `-regexp-compile mode` | stable | When a Regexp literal compiles its pattern: `lazy`, at the literal's first use (the default; a program starts without compiling the patterns it never matches), or `eager`, when the program starts (every pattern is compiled before the first line runs, the choice for failing fast and for a first match with no compile in it). A `# regexp_compile: mode` line in a file does the same for the literals written in that file. The same holds for the regexps a gem builds by interpolation while it loads. Results are the same in both modes ([decision 471](decisions/startup-S1.md)). |
| `-nil-check mode` | experimental (`runtime`) | A possibly-nil value (`T?`) where a `T` is expected: `compile` makes it a compile error until you check it (the default), `runtime` compiles it to a check that raises when it is nil, MRI's own `TypeError`/`ArgumentError` at a core operator (`"x" + nil`, `1 + nil`, `1 < nil`). A `# nil_check: mode` line in a file does the same for the code written in that file (decision 393). Under `compile`, a read that only an unannotated `[]`/`{}` rugaroo typed itself makes possibly-nil is still checked at run time, with a warning (decision 440). |
| `-union-check mode` | experimental (`runtime`) | A call on a union value (a variable that can hold, say, an `Integer` or `true`) where one member class lacks the method (`x + 1` when `x` may be `true`), or whose union argument holds a member the method cannot take (`1 + x`): `compile` makes it a compile error until you narrow the value (the default), `runtime` compiles it to a type switch where that member raises MRI's own error when it runs (`NoMethodError` "undefined method '+' for true", `TypeError` "true can't be coerced into Integer", `ArgumentError` "comparison of Integer with true failed"; a `TypeError` "no implicit conversion of C into T" at any other method). A call no member can make stays a compile error. A `# union_check: mode` line in a file does the same for the code written in that file (decision 542). |
| `-cgo` | experimental | Fiddle, FFI and sqlite3 call C through cgo instead of purego, so purego is not linked; needs a C compiler at build time. ([decision 426](decisions/426.md)). |
| `-compiler gc\|tinygo` | experimental (`tinygo`) | The Go compiler that builds the program: `gc` (the default, the `go` command) or [TinyGo](https://tinygo.org), which needs `tinygo` on PATH and makes binaries several times smaller, builds several times slower and runs many-thread programs poorly. Under `tinygo`, `-race`, `-gcflags` and `-pgo` are errors, and so is a `require` of `socket`, `net/*`, `webrick`, `open-uri`, `open3`, `fiddle`, `ffi`, `sqlite3` or `prism`; no Ruby backtraces (`RUGAROO_BACKTRACE`), and backticks/`system` do not run ([decision 443](decisions/443.md)). |
| `-race` | stable | Build with Go's race detector. |
| `-gcflags flags` | stable | Passed to `go build`, after the default `-dwarf=false`; `-gcflags=-e` shows every Go error when generated code fails to build (please report those). |
| `-debug` | stable | Keep Go's debug info (DWARF) for a debugger such as Delve on the generated Go. By default programs are built without it (`-gcflags=-dwarf=false -ldflags=-w`): smaller binaries and a quarter less compile memory; `RUGAROO_BACKTRACE=1` and panic traces do not need it ([decision 437](decisions/437.md)). |
| `-pgo profile` | experimental | `build`, `run` and `test`: a CPU profile (pprof format) recorded from this same program, passed to `go build -pgo` so the Go compiler inlines more at the program's hot call sites (profile-guided optimization; 0-15% faster in our benchmarks). A profile only helps the program it came from, and goes stale as the Ruby source changes. A missing or unreadable file is an error naming it. |
| `-profile-out file` | experimental | `build`, `run` and `test`: the binary records a CPU profile of its own run (from start to exit, at_exit handlers included; `exit!` skips it) and writes it to `file`, relative to where it runs, for a later `-pgo` build. It prints exactly what the normal build prints. See [Make a hot program faster](#make-a-hot-program-faster) ([decision 449](decisions/449.md)). |
| `-work` | stable | Keep the temporary module (`main.go`, `go.mod`) and print its path as `WORK=...`. |
| `-trace` | experimental | Run the program once under MRI, with the arguments after the file, and compile every file that run loaded. For gems that `require` files by computed name. **The run executes the program.** |
| `-trace-also "args"` | experimental | With `-trace`: one more traced run with these arguments, merged into the same binary, for a program that serves several commands. Repeatable. |
| `-rubyopt opt` | experimental | With `-trace`: an option for the MRI run, as the program's own launcher would pass it. Repeatable. |
| `-main file` | experimental | Compile from a traced entry file (the requires an MRI run loaded) instead of tracing again; `file` is the program that entry runs. |

## Make a hot program faster

Go's compiler can use a CPU profile of a program to inline more at the call sites that are actually hot (profile-guided optimization, PGO). It only helps when the profile comes from **the same program**: a shared profile of rugaroo's core library measured as noise on programs it had not seen ([#116](https://github.com/rugaroo-ruby/rugaroo/issues/116)). The loop:

```sh
rugaroo build -profile-out cpu.pprof -o prog main.rb   # a binary that profiles itself
./prog typical-input.txt                                # run it on representative input; cpu.pprof is written at exit
rugaroo build -pgo cpu.pprof -o prog main.rb           # rebuild with the profile
```

Our benchmarks ran 0-15% fewer instructions with their own profile. Record the profile again after changing the Ruby source: a stale one still builds, but the hot spots it names move.

## `rugaroo test`

Test files are found as minitest finds them (`test_*.rb`, `*_test.rb`,
`spec_*.rb`, `*_spec.rb`); with no path, `test/`. All of them load into one
program, as a Ruby test run loads them into one process. minitest's own flags
pass through: `-v`, `-s seed` (`--seed`), `-n pattern` (`--name`), `-e
pattern` (`--exclude`), `-S kinds` (`--skip`), `--show-skips`.

As with Ruby's `minitest`, `test`, `lib` and the current directory are searched by `require`. Gems the tests
require are found through the current directory's `Gemfile`, or `BUNDLE_GEMFILE`. To find what a gem defines,
rugaroo loads the test files once under MRI while it compiles: what they do as they load happens then too,
but no test runs.

The program is built as several Go packages, so an edited test does not build the core library and the gems
again, and Go does not inline, which halves its work. A test that computes for a long time runs up to twice as
slow for it: `-packages=false` builds one optimized file instead, as `rugaroo build` does, and so do
`-pgo`, `-profile-out` and `-compiler tinygo`. Any `-gcflags` of your own turns inlining back on
([decision 636](decisions/636.md)).

## `rugaroo web`

| Flag | What it does |
|---|---|
| `-addr host:port` | Listen address (default `127.0.0.1:8080`). The Run button executes code, so keep it on loopback; requests from other hosts and origins are refused. |
| `-static dir` | Instead of serving, write a static playground to `dir`: `index.html` for any web host, plus the files for `-assets`. |
| `-assets URL` | With `-static`: the URL, ending in `/`, that serves `rugaroo.wasm`, `wasm_exec.js` and `examples.json`. |

## Environment variables

For a built program:

| Variable | What it does |
|---|---|
| `RUGAROO_BACKTRACE=1` | Report an uncaught exception as MRI does, with `file:line` and `from` lines. |
| `RUGAROO_GO_STACK=1` | A Go runtime panic turned into a Ruby exception also carries its Go stack. |

For the compiler:

| Variable | What it does |
|---|---|
| `RUGAROO_INT_OVERFLOW=mode` | The same as `-int-overflow`. |
| `RUGAROO_REGEXP_COMPILE=mode` | The same as `-regexp-compile`. |
| `RUGAROO_NIL_CHECK=mode` | The same as `-nil-check`. |
| `RUGAROO_UNION_CHECK=mode` | The same as `-union-check`. |
| `RUGAROO_CGO=1` | The same as `-cgo`. |
| `RUGAROO_COMPILER=tinygo` | The same as `-compiler tinygo`. |
| `RUGAROO_RBS_COLLECTION=dir` | An `rbs collection install` directory to read gem signatures from, besides a `.gem_rbs_collection/` next to the program ([decision 457](decisions/457.md)). |
| `RUGAROO_GEM_WARNINGS=1` | Also print warnings from gem files (hidden by default, since they are not yours to fix). |
| `RUGAROO_UNTYPED_WHY=1` | Each dynamic-call warning also names where the untyped value came from. |
| `RUGAROO_UNTYPED_REPORT=1` | Print one report of where untyped values start: each root (a parameter, a return value, an instance variable, a signature) ranked by how many dynamic calls it is behind, with what left it untyped. `=path` writes the report to a file instead of stderr, listing every call site under its root (stderr shows three). |
| `RUGAROO_SIG_ORACLE=1` | With `RUGAROO_UNTYPED_REPORT=path`: compile the program's gems without their type signatures and add to the report what each signature says beside what the compiler worked out on its own ([decision 658](decisions/658.md)). |
| `RUGAROO_INFER_DEBUG=1` | Show what each method's trial compile during inference could not compile. |
| `RUGAROO_STRBUF_WHY=1` | With a compile error about a String appended to through an alias, print the path from the refused place back to the append that made the String mutable ([decision 543](decisions/543.md)). |
| `RUGAROO_STRBUF_REPORT=path` | Write what the compiler decided for each String parameter of the library and gem methods compiled in (may it take a mutable String's snapshot, and why), and each library method a mutable String reached. |
| `RUGAROO_STRBUF_CHECK=1` | Print, for a program with mutable Strings, each place the alias analysis made mutable with whether the generated Go agrees (`agree`/`DISAGREE`), how many snapshots each kind of reader took, and any append on such a place that compiled to the plain-String path. It also prints a summary of the analysis, even when the program fails to compile on a mutable-String refusal: the refused places counted by error code (O, T, D and their ivar forms), how many refused places each seed's String reaches, and each alias class's size. `=path` writes it to a file. |
| `RUGAROO_STRBUF_ALL=1` | Make every String your code appends to a shared mutable buffer, not only the ones something else holds: a stress test of that machinery. The program must still print what MRI prints, or fail to compile. |
| `RUGAROO_STRBUF_LOOSE=1` | Hold every String your code appends to untyped, as rugaroo does for a program whose shared Strings it cannot type: a stress test of that fallback. The program must still print what MRI prints, or fail to compile. |
| `RUGAROO_TYPEGRAPH_SHOW=text` | Print every type that flows into a parameter, local, ivar or return whose inference key contains `text`, with the method and line it came from: why a parameter got its type ([decision 504](decisions/504.md)). |
| `RUGAROO_TYPEGRAPH_STOP=1` | Stop after the type graph is solved, before any Go is generated. With `RUGAROO_TYPEGRAPH_SHOW`, `_DUMP` or `_CHECK` it answers a typing question in seconds on a program whose compile takes minutes. |
| `RUGAROO_TYPEGRAPH_DUMP=path` | Write every inferred type (one line per parameter, local, ivar and return, sorted) to `path`, so the types two compiler versions infer for a program can be compared with `diff`. |
| `RUGAROO_TYPEGRAPH_CHECK=1` | Print each call in a gem that passes an untyped value, or a container of them, to a parameter inferred with a narrower type. Such a call converts at run time and raises if the value does not fit, so the count should be 0. |
| `RUGAROO_CODEGEN_CHECK=1` | Print each conversion the generated program makes where a value is passed to a parameter, returned, or stored in an instance variable, one line per place (file:line, the kind, what it binds, the value's type and the wanted type), then a count by kind. `copy` is the costly kind: a whole Array or Hash rebuilt as another element type on every call, where two parts of the compiler typed the same value differently. `box`, `assert` and `opt` are cheap. Each line also says where the value came from and what the type graph made of it, and `agree` lines (with a summary) compare each instance variable's and inferred return's type with the graph's. |
| `RUGAROO_INFER_GENERIC=1` | Experimental. When a program fails to compile because one method is called with values of different classes (`id(1)` and `id("a")`), compile it again with that parameter typed per call, as a Go type parameter ([decision 503](decisions/503.md)). A program that compiles without it is unchanged. |
| `RUGAROO_NO_INFER_CACHE=1` | Do not use the inference cache (nor the output cache, which sits on it). By default `gen`, `build` and `run` keep the parameter types they inferred in the user cache directory (`rugaroo/infer/`), so the next compile of an unchanged program skips inference; any changed input file compiles from scratch. The output is the same either way. |
| `RUGAROO_NO_OUTPUT_CACHE=1` | Do not use the output cache. By default `gen`, `build`, `run` and `test` keep the generated Go and its warnings in the user cache directory (`rugaroo/out/`; `test` also the packages it splits that Go into, `rugaroo/pkg/`), and a compile whose compiler, source files, options, `RUGAROO_*` settings and boot or trace results are all unchanged returns it without compiling (a `-trace` run still runs the trace first). A debugging setting that prints from inside the compile (`RUGAROO_INFER_DEBUG`, `RUGAROO_PRUNE_DEBUG`, ...) always compiles. The output is the same either way. |
| `RUGAROO_CACHE_MAX_MB=N` | The output cache's size cap in megabytes (default 2048). Each write removes the least recently used entries past it (a hit counts as a use); the inference cache (`rugaroo/infer/`) is capped at a quarter of it. |

The repository's [CLAUDE.md](../CLAUDE.md) lists the variables for working on
rugaroo itself.
