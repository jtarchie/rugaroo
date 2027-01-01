# CLAUDE.md

rugaroo: transpiles a typed subset of Ruby (rbs-inline `#:` annotations) to a single Go file. README.md is the user-facing intro and docs/README.md indexes the user docs (getting-started, support, gems, cli; a new library or CLI flag needs its row in docs/support.md or docs/cli.md, enforced by `TestSupportDoc`/`TestCLIDoc`, decision 373); docs/design.md holds the goals and the index of numbered decisions, one file each in `docs/decisions/NNN.md` ("decision N" anywhere means that file; docs/history.md is the early walkthrough, superseded where they disagree). The decisions are binding: read the relevant file before changing behavior, and add or amend one when a new decision is made. A new decision is the next-numbered file (last: 672): `# Decision N`, then a `**Rule:**` line (one present-tense sentence, what is true now; it is the index row), then the text. A decision fully replaced later becomes a stub (`*Superseded by decision M.*` + gist + the `git show` of its full text); amending one updates its Rule line if the rule changed; when one amends an older decision, also add a "see also" pointer inside the old file. The index table in design.md is generated: run `scripts/design-index` after adding or retitling a decision (`TestDesignIndex` fails when it is stale).

## Commands

```sh
git submodule update --init         # gems/*: vendored gem sources; the build embeds their mirror in vendored/ (scripts/vendor-gems; decision 328)
bundle install                      # rbs, rbs-inline, webrick (needed by tests)
bundle install --gemfile examples/135_roundhouse_blog/Gemfile   # example 135's roundhouse-rugaroo gem, from GitHub
go test ./...                       # the oracle and the gate before a commit: every program compiles and equals MRI, no example's Go gets worse than testdata/shape.tsv (decision 621). A program whose Go already matched MRI is not built or run again (pass cache, `os.UserCacheDir()/rugaroo-test/pass`; decision 544), and one the same compiler compiled from the same files is not compiled again (`rugaroo-test/compile`; decision 633; stderr says how many compiled). With `-parallel 4` on a shared machine: 0.8 min with nothing changed (`-count=1`), 3.6 min after a compiler edit, 6.6 min after an edit to a helper every program keeps (2026-12-30). A test in the root package that calls `t.Parallel()` calls `slot(t)` next (`TestSlots`)
go test -run 'TestExamples/each/005_word_count' .   # one example
go test -run 'TestRun/^string_' .             # behaviour snippets by prefix
go test -run 'TestErrors/^regexp$' .          # one compile-error archive
go test -run 'TestMinitest/^string$' .        # one minitest file (testdata/test/string_test.rb), vs MRI
go run ./cmd/rugaroo test testdata/test --seed 1  # the whole suite as one program, as `minitest testdata/test` (slow to build: decision 81); stops today on program-wide rules (decision 582)
go run ./cmd/rugaroo test testdata/test/array_test.rb --seed 1 -v   # one test file (any minitest flags); a dir runs them all as one program
RUGAROO_RUN_SKIPPED=1 go test -run TestRun .    # also run `# skip:` known failures
RUGAROO_INT_OVERFLOW=wrap go test ./...         # the suite in another --int-overflow lane (wrap or promote); testdata/int-overflow/<mode>-skip.txt leaves out what pins another mode (decision 372)
go test -tags deep -shuffle=on ./...   # the morning's and the release's checks: adds the examples' vet + golangci-lint, -race, inlined builds and the slow single tests, no pass cache or compile memo, tests in a random order whose seed it prints (decisions 621, 633)
go test -run TestExamples . -update # record the examples' shapes (lines, dynamic calls, every-name switches) in testdata/shape.tsv after a rise that is meant, or an improvement to hold; -run one example updates its row
go test -run 'TestStripped$' .                # examples, testdata/run and testdata/test without their type annotations, against MRI: a wrong answer or a Go build failure fails, a compile error must be in testdata/stripped.tsv, which only shrinks (`-update` after a gap is closed); exclusions and known failures in testdata/stripped-skip.txt (decision 629). 40 s warm; part of `go test ./...`
RUGAROO_LAYOUT=packages go test .        # the suite over the module of packages gen -out writes (internal/layout, decision 597)
RUGAROO_REGEXP_COMPILE=eager go test ./...      # the suite with Regexp literals compiled at start instead of at first use (decision 471)
RUGAROO_TEST_TIMING=run.tsv RUGAROO_TEST_KEEP=keep/ go test -json ./... > run.json; scripts/test-time run.json run.tsv   # where a run's time goes: per-step log (build cache hit/miss, -race, MRI/rbs cache, lint) and every program's main.go (docs/research/test-time-2026-11.md)
RUGAROO_NO_MRI_CACHE=1 go test -count=1 ./...   # everything runs: no MRI, rbs, pass or compile cache (`os.UserCacheDir()/rugaroo-test/{mri,rbs,pass,compile}`; the first two's key: Ruby description, TZ, LANG/LC_ALL, checkout dir, sha256 of Gemfile.lock, extra args, sources; decisions 272, 435)
RUGAROO_NO_PRUNE=1 go run ./cmd/rugaroo build -work ...  # emit the whole prelude (debugging the pruner)
go -C scripts/gen-encoding-fixes run .        # regenerate MRI's corrections to x/text's encoding tables, Encoding constants and names (decision 380); rerun after a Ruby or x/text upgrade
ruby --disable-gems scripts/gen-mri-methods > internal/compiler/mri_methods.go   # regenerate the core methods respond_to? answers for (decision 627), then gofmt it; rerun after a Ruby upgrade
go -C scripts/gen-grapheme run .             # regenerate the grapheme-cluster table from MRI's Unicode properties (decision 563); rerun after a Ruby upgrade
RUGAROO_INFER_DEBUG=1 go run ./cmd/rugaroo run x.rb    # what each method's trial compile during inference could not compile
RUGAROO_TYPEGRAPH_SHOW='Lexer#p' go run ./cmd/rugaroo gen ... >/dev/null  # every type flowing into the type graph's slots whose key holds the text (`a|b` for several), with method, line and reason: why a parameter got its type (decision 504)
RUGAROO_TYPEGRAPH_STOP=1 RUGAROO_TYPEGRAPH_CHECK=1 RUGAROO_TYPEGRAPH_DUMP=types.tsv go run ./cmd/rugaroo gen ... >/dev/null  # the fast loop for a typing rule: solve and stop before codegen (rubocop: ~25 s, not minutes); CHECK lists gem calls wider than their parameter (must be 0), DUMP writes every slot's type to diff two compilers; SHOW works here too
RUGAROO_PRUNE_DEBUG=1 go test -run TestBootAutoload .  # gem programs: why each method name was reached, live gem classes (decision 169)
RUGAROO_DISPATCH_DEBUG=1 go run ./cmd/rugaroo build x.rb   # why a Kernel/Object name keeps a Go method instead of a type-switch dispatcher (decisions 212-213); =all for every owner
RUGAROO_GEM_WARNINGS=1 go run ./cmd/rugaroo gen ...       # also print gem files' warnings (skipped statements, nil constants: decision 205)
RUGAROO_ARM_DEBUG=1 go run ./cmd/rugaroo gen ...          # why an untyped receiver's block call has no arm for a class (it raises NoMethodError there; decision 444)
RUGAROO_TIMING=1 go run ./cmd/rugaroo gen ...             # per-phase wall time on stderr, for each pass; the pass that solves the type graph ends in `graph`, the final one in refine, infer, emit, format
RUGAROO_NO_FILE_REUSE=1 go run ./cmd/rugaroo gen ...      # parse every source and gem file again in each pass (A/B for decision 479)
RUGAROO_NO_OUTPUT_CACHE=1 go run ./cmd/rugaroo gen ...    # compile even when `os.UserCacheDir()/rugaroo/out/` holds this program's Go (decision 510; RUGAROO_NO_INFER_CACHE=1 turns off both caches)
RUGAROO_INFER_GENERIC=1 go run ./cmd/rugaroo run x.rb      # a program that fails because a parameter's calls disagree is compiled again with type parameters (decision 503; off by default)
RUGAROO_TREE_CHECK=1 go run ./cmd/rugaroo gen ...         # each def whose syntax tree a pass rewrote in place (what decision 479's cache drops)
RUGAROO_STRBUF_WHY=1 go run ./cmd/rugaroo gen ...         # with a mutable-String O/D error, the alias path from the refused place back to the append that seeded it (decision 543)
RUGAROO_STRBUF_REPORT=f.txt go run ./cmd/rugaroo gen ...  # the snapshot walk's answer for every String/untyped parameter of the library methods compiled in, and each library callee a mutable String reached
RUGAROO_STRBUF_CHECK=1 go run ./cmd/rugaroo gen ... >/dev/null  # each place of the mutable-String alias class with agree/DISAGREE against the Go, snapshots by kind, appends on a class place that compiled to 382/405's buffer; also, even when the solve refuses, refused places by code (O/T/D, -ivar) and by seed, and each alias class's size; =path writes a file
RUGAROO_STRBUF_ALL=1 go test -run 'TestRun|TestMinitest' .   # the stress lane: every String user code appends to is a *StrBuf; each program equals MRI or fails closed (decision 543 §14)
RUGAROO_STRBUF_LOOSE=1 go test -run 'TestRun|TestMinitest' .   # the fallback's lane: every program compiles as one whose shared Strings the typed analysis refused, each String user code edits held untyped (decision 619); equals MRI or fails to compile, except what an untyped value already gets wrong in any program
RUGAROO_GEM_WARNINGS=1 RUGAROO_UNTYPED_WHY=1 go run ./cmd/rugaroo gen ...  # each dynamic-call warning names the root of its untyped receiver (sig untyped, widened local, unannotated return, ...)
RUGAROO_UNTYPED_REPORT=1 go run ./cmd/rugaroo gen ... >/dev/null  # one report: the roots of untyped receivers ranked by dynamic-call sites, each with the rule and uses (or writes, returns, sig) that left it untyped; =path writes a file; both inference lanes (internal/compiler/untypedreport.go)
RUGAROO_SIG_ORACLE=1 RUGAROO_UNTYPED_REPORT=out.txt go run ./cmd/rugaroo gen ... >/dev/null  # what inference would have to learn to need no signature: compiles the gems without theirs and appends an `oracle` line per method, parameter and ivar a signature types (miss/part/same/differ, the untyped calls behind it, both types, why); `=rackup,roda` keeps those sig/gems folders, for a program that does not compile without them; RUGAROO_SIG_ORACLE_TELL=names.txt applies the listed `Class#method`/`Class@ivar` signatures, a what-if for a rule (decision 658)
RUGAROO_CODEGEN_CHECK=1 go run ./cmd/rugaroo gen ... >/dev/null  # each conversion the final pass emits at an argument, return or ivar store (copy/box/assert/opt/union/other) and a count by kind: `copy` is a container rebuilt per call where the graph's type and codegen's disagree (decision 512); each line also carries the value's origin and the graph's side (`O=` call/callret/ivar/local, `OV=` that origin's graph slot, `GV=` the graph's type of the expression, `GT=` its return or ivar slot, `R=` blk/inf/sig for a return), and `agree` lines compare every ivar and inferred return with its graph slot, and every user or gem call's type with the graph's for that call (`agree call`: a rule one side has and the other lacks)
RUGAROO_DYN_COUNT=1 go run ./cmd/rugaroo build -o prog x.rb; RUGAROO_DYN_HITS=hits.txt ./prog   # each dynamic call site's execution count ("id count file:line name on type argc=N [kw=N|kwsplat]"); keys join RUGAROO_UNTYPED_REPORT's sites
scripts/untyped-profile examples/124_liquid/main.rb ...   # which types the untyped receivers of real runs held: a RUGAROO_DYN_COUNT=types build (each site's count, then a tab and `GoType=count` per type) joined to RUGAROO_UNTYPED_REPORT's roots, ranked by share of each program's dynamic calls; what one run saw suggests a rule, never a type (docs/research/untyped-profile-2026-12.md)
RUGAROO_BACKTRACE=1 ./prog                       # a built program reports an uncaught exception as MRI does, file:line and from lines (decision 178)
RUGAROO_GO_STACK=1 ./prog                        # a Go runtime panic turned into a Ruby exception carries its Go stack (decision 324)
RUGAROO_COST=1 go test -run TestCompileCost -v .    # compiled functions + compile time/memory of 005_word_count, 064_observable, 116_cuba_web (#96); or a comma list of examples
RUGAROO_CPUPROFILE=gen.prof go run ./cmd/rugaroo gen x.rb > /dev/null  # CPU profile of the compile itself (go tool pprof -top gen.prof)
go -C scripts/census run . /path/main.go           # what a generated main.go spends its functions on (forwarders, Dyn wrappers, stubs); ./inst walks generic instantiations
scripts/gen-compare OLD NEW [--spinel DIR] [--only GLOB] [--keep DIR] [-j N] [-v]   # which examples/testdata/benchmarks generate different Go under two CLI binaries (`go build -o OLD ./cmd/rugaroo` at two commits), newly compile or newly fail; ~20 min for everything at 4 jobs, --only narrows
scripts/combo-sweep BIN [-n 400] [--seed 1] [-j 6] [--keep DIR] [--tsv FILE]   # small programs that combine features (where a def lives, parameters, guard, last statement, rescue, call) against MRI, failures grouped by cause; 2,400 in ~3 min (decision 669)
scripts/agree-check [--only GLOB] [--lines FILE] [--top N] [-j N]   # where code generation and the type graph type a call differently, over examples, testdata/run and testdata/test: "own" sites (the receiver agreed, the call's rule is on one side only), by shape; ~10 min (docs/research/shape-specific-logic-2026-12.md)
scripts/benchmark-sidekiq   # Sidekiq jobs per second and memory, MRI against rugaroo, on a redis-server it starts itself; ~5 min, idle machine (decision 608)
scripts/number-sweep BIN [-v]   # core methods given a Float only the run knows, against MRI, under a built rugaroo (decision 610; TestNumberSweep); -v lists what raises where MRI answers
scripts/linker-dead main.go                          # what a generated main.go costs the Go compiler by kind, and the part the linker then drops; --tsv lists every function with its bytes and alive|dead; --check base.go new.go fails when new.go removed or stubbed a function base.go's linker keeps (docs/research/test-time-2026-12-funcs.md)
go test -run '^$' -fuzz FuzzCompile -fuzztime 60s .              # fuzz targets: FuzzCompile (.),
go test -run '^$' -fuzz FuzzParseType -fuzztime 30s ./internal/rbs # FuzzParseType/FuzzParseMethodType (rbs),
go test -run '^$' -fuzz FuzzTranslateRegexp ./internal/compiler    # FuzzGoMethodName/FuzzTranslateRegexp (compiler)
go run ./cmd/rugaroo stubs && go vet -tags rugaroo_prelude ./prelude/go   # type-check prelude/go helpers against generated stubs (decision 154; TestPreludeGo does the same)
go test ./internal/rbs              # RBS parser unit tests
golangci-lint run ./...             # repo lint (.golangci.yml)
BUNDLE_GEMFILE=gemfiles/rubocop.gemfile bundle exec rubocop                 # Ruby lint, default cops (.rubocop.yml). Autocorrect with care outside scripts/ and cmd/: rugaroo reads the exact syntax of testdata/, examples/, prelude/ and benchmarks/ (`#:` comments, `%x{}` Go bodies, param names) and fixtures pin constructs, so each cop disabled in .rubocop.yml says what it would break; run the narrow test for any file you autocorrect there; `-a` is fine on scripts/ and cmd/
govulncheck ./...                   # known vulnerabilities in deps/std the code reaches; needs network, so not part of go test (decision 371)
go run ./cmd/rugaroo run examples/NN_x/main.rb        # transpile, build, run; warnings go to stderr
RUGAROO_CGO=1 go test -run 'TestMinitest/^(fiddle|ffi|sqlite3)$' .   # Fiddle's cgo backend lane instead of purego (decision 426)
go run ./cmd/rugaroo run --int-overflow=promote x.rb  # Integer past 64 bits: raise (default), wrap, or promote to a Bignum; a `# int_overflow: promote` line in the file does the same (decision 372)
go run ./cmd/rugaroo build -work -gcflags=-e examples/NN_x/main.rb  # keep main.go (WORK= path on stderr), show every Go error
scripts/rubyspec-coverage --missing   # ruby/spec core method files the prelude names, per class (#49; clones ruby/spec to the cache)
go run ./cmd/rubyspec -reasons 20 core/integer   # run ruby/spec directories under rugaroo (decision 127); `core` runs each core/* dir, -v lists every skip; the pinned checkout lives in `os.UserCacheDir()/rugaroo-rubyspec`
(cd "$(go run ./cmd/rubyspec -print-root)" && ls language/*_spec.rb) | xargs go run ./cmd/rubyspec -j 6   # the language specs, one program per file: 94 s, where `language` as one program takes 20 min (decision 672)
go run ./cmd/rubyspec library/matrix              # a library spec's gems come from the repo Gemfile (-gems dir; decision 409): add the gem there before measuring it
go run ./cmd/rubyspec -record language core library   # rewrite testdata/rubyspec/<goos>-<goarch>.txt, the examples that do not pass; without -record a run is compared with it and exits 1 on a regression (decision 631; ~25 min, only linux-amd64 is recorded)
go run ./cmd/difftest -time 5m -j 4        # write Ruby programs, run them under MRI and rugaroo, report each difference as a small program (decision 639); prints its -seed, -only array,locals narrows, a DIR or file.rb runs written ones; exits 1 on a silent difference, broken Go, a crash or a hang
bundle exec tyda path/to/file.rb        # inferred RBS for unannotated Ruby (dev aid, see below); --diagnostics for JSON Lines
bundle exec scripts/prelude-untyped-audit [--summary]   # the prelude's untyped signatures beside rbs core/stdlib's, with a verdict (#106)
```

`go test` fails fast unless `ruby` is the release `.mri-version` names (decision 413: moving releases is one commit with the Gemfile pins), `bundle install` has been run, and, under `-tags deep`, `golangci-lint` is on PATH. Gem executables are not on PATH on this machine, so use `bundle exec rbs-inline ...` for manual runs. Stderr lines like rdoc "already initialized constant" warnings are noise.

## When to use tyda

`tyda` (Gemfile, development group) infers RBS from unannotated Ruby and prints it. It is not part of the build or tests: rugaroo's own inference (decisions 36, 146, 183) is the authority, and the two disagree by design (tyda emits `untyped` where unsure and keeps literal types like `1 | "one"`). Reach for it when:
- annotating a legacy file or a vendored gem (decision 110/160): run it, keep the concrete signatures, widen literals, fill the `untyped` ones by hand.
- a program fails inference and you want a second opinion on a parameter or return type before adding a `#:`.
- an rugaroo inference result looks wrong: if tyda agrees with MRI's behaviour and rugaroo does not, that is a bug to file.
Never feed its output into the compiler automatically, and never loosen rugaroo's typing to match it.

## What a passing example means

For each `examples/*/main.rb`, `TestExamples` (rugaroo_test.go):
1. runs `rbs-inline` + `rbs validate`. A `require "x/y"` line adds `-r x-y`, so annotations must be valid RBS.
2. runs `Compile`, then `gofmt`, the shape check against `testdata/shape.tsv` (decision 621) and `go build`; under `-tags deep` also `go vet` and `golangci-lint` with `.golangci.generated.yml` (the generated Go must lint clean).
3. requires stdout **and** exit code to equal `ruby main.rb`.

Generated programs are built with `-trimpath`, plus, under `-tags deep`, `-race` when they start goroutines (decision 88) (`-trimpath` lets the build cache hit across temp dirs; the first run after a Go upgrade rebuilds the race std once). Under `-tags deep` examples are vetted and linted in one pass over a shared module after all of them pass. MRI output is cached by source, Ruby version, TZ and checkout directory (so worktrees do not share entries holding `__dir__`).

Add one new example per new feature, numbered next in sequence, always `NNN_name` (three digits): a plain program that shows the feature and prints what it computes (examples are scripts, as in a Ruby project's `examples/`; behaviour checks go in `testdata/test`). User code must run on MRI unchanged. There are no golden Go files; MRI's output is the only expectation.

Smaller cases go in `testdata/`:
- `testdata/test/<area>_test.rb`: minitest files (decision 81), preferred for new behaviour checks. `TestMinitest` runs each with `--seed 1`; MRI must pass (else the test is wrong), then rugaroo's output must equal MRI's apart from timings, and every assertion's operands must equal MRI's (the trace oracle, decision 105: `RUGAROO_MT_TRACE` on both sides, MRI preloading `testdata/mt_trace.rb`; the failure names the test and both operands). So a message rugaroo words differently by design (decision 20's `TypeError`) is checked with `begin`/`rescue` and a class check, not `assert_raises`, which logs the message. Tests must not print. One file per area (`array`, `control`, `number`, ...); all files load together into one program (decision 84), as Ruby loads a suite into one process, so each file keeps its classes and constants inside a `module <Area>Tests` namespace, prefixes its top-level helper defs (`array_ident`: a top-level def is a private method on every object), and reopens core classes only to add methods. Don't name a top-level method `describe` (minitest's Kernel#describe; decision 83). Check the suite loads in one MRI process: `ruby $(ruby -e 'print Gem.bin_path("minitest","minitest")') testdata/test --seed 1`.
- `testdata/run/<area>_*.rb` (print-and-compare; keep for what tests output itself: `puts`/`p`/`print` formatting, exit status, crashes, stdin): `TestRun` gives each file the MRI stdout/exit-code comparison but skips rbs and lint, so each file costs one `go build` (the prelude is pruned to what the file reaches, decision 49; built with `-gcflags=-l`, and `-race` under `-tags deep`, prelude `//line`s pinned to `:1` and no DWARF so the build cache only grows for what an edit reaches, decision 88). A program's fixed cost on a warm run is about 1 s (link + run), its compile 2-50 s, so one file per area (`<area>_output.rb`) keeps the suite readable more than fast: add checks to the area's file (renaming top-level defs, constants and locals that collide, decision 14) rather than a new file. Files that exit non-zero, call `exit`, or need a file-wide magic comment stay standalone.
- `testdata/errors/<area>.txtar`: each `-- name.rb --` is compiled as `main.rb`. `# error: text` lines must all appear in the compile error. `# warning: text` lines must each match a warning. Every case needs at least one of them (a case with only `# warning:` lines must compile); what must compile cleanly belongs in `testdata/test`.
- `# args: a b`, `# env: K=V` and `# stdin: "Go-quoted\n"` (repeatable) feed both MRI and the binary; `# load_path: dir` (repeatable, relative to the file) is `-I dir` for both `ruby` and the compile; `# stderr: match` also compares stderr (only where MRI prints no backtrace).
- `# skip: reason` in either marks a known failure, which is skipped unless `RUGAROO_RUN_SKIPPED=1`. When you fix the bug, remove the line.

## Compile time over run time

rugaroo is a compiler, not a Ruby runtime written in Go. When Ruby code needs new support, take the first of these that works:
1. Resolve it in `internal/compiler`: expand a class macro, `define_method`, `method(:name)` or `send` with a known name into ordinary classes, methods and direct Go calls.
2. Give the value a static type, so the call is direct: fix inference, or use the gem's `sig/`. An untyped receiver costs a type switch on every call.
3. Generate code specific to the program (a type switch over its classes, a slot per name).
4. Only then add a run-time helper in `prelude/go`, for what depends on run-time values. The decision file says why 1-3 cannot do it.

Never: `eval`, `reflect`, an interpreter, or a method table looked up by name. Core and stdlib methods in `prelude/` are the library, not a run-time mechanism, so they are fine. For a gem program, compare the dynamic call sites before and after (`RUGAROO_UNTYPED_REPORT=1`); a change should not raise them without a reason.

## Architecture

- `rugaroo.go`: public `Compile`. It embeds `prelude.rb` + `prelude/*.rb` + `prelude/go/*.go` via `//go:embed`. `prelude.rb` `require_relative`s the core (what MRI defines without a require); a library file is instead mapped from its require name in `internal/compiler/libs.go` and loads only when user code has a literal `require` for it (decision 155), `require_relative`-ing what MRI's own file loads. A new `.rb` prelude file goes in one of those two places; `prelude/go/*.go` files are globbed and always loaded, so a core helper may name a lib's type only inside a single-type `case` (the pruner drops it).
- `internal/compiler`: one `Compiler` holds the closed world (prelude + one user file). Parsing uses Prism via `go-ruby-prism` (WASM/wazero; its compilation cache is `os.UserCacheDir()/rugaroo/wazero`, off with `RUGAROO_NO_WASM_CACHE=1`). Pipeline in `compiler.go`:
  `loadPrelude` → `collect` (declare classes/methods/consts: `collect.go`, types in `model.go`) → `link` (resolve supers, includes, signatures: `link.go`) → `discoverIvars` (dry-run bodies for ivar types: `gen_ivars.go`) → `emitProgram` (`decls.go`, with the emitters in `emit_*.go`) → std-import table + gofmt (`format.go`; no go command needed).
  - `gen.go` and `gen_*.go`: per-function statement codegen (`fctx` in `gen.go`; loops, case, rescue, locals, conditions, analysis, method and main emission each in their own `gen_*.go`; expressions in `expr*.go`). A "tail" (none/return/assign) threads the value-producing position through statements. Parameters typed from use take their types from the type graph (`typegraph.go`, decision 504): one solve over the program's methods, before code generation; return types are still inferred by running gen inside `probe` (output discarded, types recorded) and then running it again for real.
  - `dynamic.go` (and `dynamic_*.go`: wrappers, blocks, send, the runtime text): generated `rbDynName` dispatchers + `DynName(...any) any` wrappers for calls on `untyped` values. There is no `reflect`: everything comes from the closed world.
  - `naming.go`: the operator → Go name table. It must stay injective against camel-cased names (decision 3).
  - Errors are `panic(compileError)` via `errorf`/`unsupported`, recovered in `compile`. Messages carry `file:line`. Warnings (`warn`) are deduped and printed by the CLI/test.
  - When the generated Go doesn't parse, the raw output is written to `$TMPDIR/rugaroo-bad-output.go`.

- `prelude/`: the core library in Ruby; its conventions (`%x{}`, `@go_type`, `prelude/go/` helpers) are in `prelude/CLAUDE.md`.
- `gems/<name>/`: vendored pure-Ruby gems as git submodules, mirrored into `vendored/<name>/` by `scripts/vendor-gems` (committed; `TestVendoredMirror` fails on drift) so the embed works from the module proxy; they run on MRI unchanged and are embedded and compiled as user code when required (`vendoredLibs` in `libs.go`, decision 328); `TestVendoredGemsMRI` runs each one's `test/*_test.rb` under MRI with its lib on the load path. sqlite3-fiddle (github.com/rugaroo-ruby/sqlite3-fiddle) is the first; its CI also compiles its test with rugaroo.


### Key representation rules (details in docs/decisions/)

- `T?` → `*T`, except a leaf class's `C?`, which is its `*C` with nil as nil (decisions 359-360). `Opt()`/`Ref()` at `untyped`/optional boundaries.
- Methods on struct classes/modules → free funcs `Owner_Name[Self]` + forwarding methods on each concrete class (Go embedding would bind `self` wrongly); a class body whose signature names no `Self` takes `self OwnerI` instead (decision 210). Module constraints are derived from what the module body calls on `self`.
- Generic methods (RBS `[X]`) are always free funcs.
- Blocks: a method is a Go iterator (`iter.Seq`) only when block and method both return void and the method only yields. Otherwise the block is a closure; a valueless `break` out of a call statement unwinds with a sentinel panic (`rbBreak`, so `ensure` runs; decision 241), and a gem method's block `return` does the same through a per-call `rbReturn` token (decision 247). User code's block `return` does too, or, when a call statement passes the block to a top-level def that only yields, sets a flag the def's `_blkRet` twin checks after each yield (decision 541); a block run on another goroutine (`Thread.new`) keeps the compile error, as do `break v` and a `break` whose call value is used.
- `raise` → `panic`, `rescue` → `defer`/`recover`. Uncaught exceptions print `msg (Class)` and exit 1, like MRI.
- `Hash` is insertion-ordered. `Hash#[]` returns `V?`. `Hash.new(default)` and `Hash.new { |h, k| ... }` are supported (decision 5), but `[]` stays `V?` so a typed caller still nil-checks or uses `fetch`.

## Repo conventions

- Lint: `.golangci.yml` covers the repo (depguard, cyclop, wrapcheck, …). `.golangci.generated.yml` is the same set minus `unused`/`unparam`/`revive` naming, and it applies to transpiler output. Fix codegen instead of loosening it.
- Commit after each green milestone (e.g. a new example passing), in the style `rugaroo: <feature> (example NN)`.
- GitHub issues use three sections: `## Why` (the problem, and what Ruby code fails today), `## What` (a bullet list of the behaviour to build, ending with which example or testdata file proves it against MRI), and `## Notes` (pointers to existing helpers, gotchas, and relevant docs/design.md decisions). Write for a junior PM and a junior engineer: plain words, a short explanation of any Ruby or Go term, and no assumed context. Before filing, check the roadmap issues (#1 stdlib, #2 CLI) so you don't duplicate them, and link #1 or #2 from new issues.
