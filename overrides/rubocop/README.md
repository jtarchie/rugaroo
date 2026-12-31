# overrides/rubocop

Compiles the rubocop CLI with rugaroo (#149, decision 444): rubocop 1.93.0, rubocop-ast 1.54.0 on its `prism`
engine, regexp_parser 2.13.1 (and parallel 2.3.0, racc 1.8.1), every registered cop, no `eval`, and no parser gem.
The compiled binary's stdout and exit status equal MRI's on the test inputs (`docs/research/rubocop/results-2026-11-12.md`
has the 1.92.1 numbers, decision 515 the 1.93 ones).
Two known differences: no "Did you mean" suggestions (`DidYouMean` is not in rugaroo), and a file holding an Integer
literal past 64 bits is one `Lint/Syntax` offense (decision 372).

- `gem-patches/<gem>-<version>.patch`: applied with `patch -p1` to a copy of the installed gem. Each one replaces a
  dynamic Ruby feature a compiled program cannot do, or rewrites a line the same way under MRI. Two drop behaviour:
  ERB in `.rubocop.yml` raises `RuboCop::Error`, and the config duplicate-key warning is gone. Decision 444 lists
  every hunk and why.
- **Prism engine only, no parser gem** (2026-11-28, decision 515; was decision 496's translation layer):
  rubocop-ast 1.54 builds its nodes straight from Prism 2's tree (`PrismCompiler`) and ships a copy of the parser
  gem's source layer (`vendor/parser`: buffers, ranges, source maps, diagnostics). `rubocop-ast-1.54.0.patch` always
  loads that copy (`ParserSource::VENDORED = true`, so MRI runs the same files), with each `require_relative` written
  out instead of a loop, makes `parser_whitequark` and `parser_prism` raise (no `Prism::Translation`, no
  `Class.new(base)`), drops the `Builder`/`BuilderPrism` autoloads (both need the parser gem), keeps the vendored
  buffer from making a UTF-32LE copy (a compiled String carries no encoding) and keeps the matcher hunks.
  `rubocop-1.93.0.patch` moves `TargetRuby::DEFAULT_VERSION` from 2.7 to 3.3, prism's lowest, so a project with no
  target still runs. TargetRubyVersion below 3.3 is an error, as it is for the prism engine under MRI without parser.
- **Per-file setup cached** (2026-11-23): `rubocop-1.93.0.patch` works out once per cop class what
  `Team#roundup_relevant_cops` redid for every cop of every file (enabled, Ruby/Rails target, and whether the cop has
  Include/Exclude patterns at all), and `Commissioner` keeps its callback and restricted maps as positions per list
  of cop classes (`Base#ready` makes new cop objects for every file, so objects cannot be the key). Same output as
  MRI; 250 files of a Rails app: compiled 44.81G -> 42.39G instructions (-5.4%), MRI -4.8%. It skips any override of
  `relevant_file?`/`excluded_file?` for cops without Include/Exclude: none in rubocop or the plugins installed here.
- **Parallel's Ractor mode** (2026-11-28): `parallel-2.3.0.patch` makes `ractor_block` raise `NotImplementedError`
  naming the option, and the Ractor worker's `klass.send(method_name, ...)` a raise. That `send` took its name from
  `options[:ractor]`, so it could name any method: the one computed send on an untyped receiver with no bounded name
  set, which kept every method name's dispatcher and wrapper in the binary. *Behaviour dropped: Parallel's ractor:
  option; rubocop never passes it.*
- `main.rb`: `exe/rubocop`'s non-server path (`--server` is not supported).
- `setup`: copies the installed gems into the work dir once and applies the patches (`GEM_DIR` to use other gems).
  The work dir is `RUBOCOP_WORK`, else `$TMPDIR/rugaroo-rubocop`: outside any project, because rubocop reads the
  `.rubocop.yml` above its inputs (this repository's loads Bundler, which is not compiled).
- `build [rugaroo]`: traces `main.rb` under MRI and builds `$W/rubocop`. `DEBUG=1` builds with `-gcflags=-l` (no inlining): on `116_cuba_web` 23% less compile CPU and 20% less peak memory than the default, and a binary 1.2-1.7x slower; adding `-N` saved 8% more CPU and ran 1.7-3.3x slower than the default.
- `check path...`: compiled vs MRI on each file or directory (relative to the work dir): SAME, or DIFF with the cops
  that raised. Copy inputs into the work dir.
- `bench path...`: median of 5 interleaved runs, MRI vs compiled.

```sh
./build                                          # ~5 min transpile, then the Go build (~3 min, 18-24 GB)
W=${TMPDIR:-/tmp}/rugaroo-rubocop
cp ../../prelude/array.rb $W/array.rb; cp ../../examples/005_word_count/main.rb $W/word_count.rb
./check a.rb array.rb word_count.rb
./bench array.rb
DEBUG=1 ./build                                  # ~4 min Go build; check works the same, bench is meaningless
```

To move to a new rubocop: install it, update the version in `setup`, regenerate each patch from the old one
(`patch` reports what did not apply), then `./build` and `./check` until every input is SAME.
