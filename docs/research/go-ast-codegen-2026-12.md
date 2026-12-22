# Go AST codegen: research and plan (2026-12-20)

Goal: codegen builds `go/ast` nodes instead of Go text, so later work (rewrites, inlining, peepholes, structural checks)
operates on structure, not on strings.

## Where we are

Three text layers feed one parse:

| Layer | What | Sites (non-test) |
|---|---|---|
| Decls | `c.w(format, ...)` into `c.out` (classes, adapters, dispatchers, tables, method headers) | 392 |
| Statements | `f.emit(format, ...)` into `f.buf`, one line each; blocks opened/closed by text (`"if %s {"` ... `"}"`) and `f.indent++/--` | 1,018 emits; 186 openers, 165 closers, 230 indent moves |
| Expressions | `expr.code string`, composed with `+` and `Sprintf` | 868 `code:` literals, 570 `Sprintf` |

Then `formatGo` (format.go) parses the whole file and every lazy `emitNext` batch, and the existing AST passes run:
prune (1,848 lines), `specializeSelf`, `inlineBlockLoops`, `inlineIdxSet`, `inlinePush`, `keepPCs`, `addFrameLabels`,
std imports, `format.Node`, `tidyBraces`. So an AST stage already exists; it starts late, after all decisions are made.

Text-only machinery that the AST would replace:
- Buffer surgery: `f.buf.Len()` marks, `insertAt`, `emittedSince`, `Reset`/re-slice in expr_union, probe's buffer swap (~20 sites).
- Code-string inspection: ~80 sites (`CutPrefix(code, "Array_Op_idx[")`, `wrapped`, `pinnable`, `isSimpleGo` regex,
  `goOperand`/`goBareLit` which already call `goparser.ParseExpr`, `goConstExpr` scanner, `inlineOperator`'s
  `strings.Index(body, "self")` splice, `replaceIdent`, `gen.go:600`'s "is this a statement" suffix test).
- Hand Go that stays hand Go: 1,915 `%x{}` bodies in the prelude, 91 `prelude/go` files (64k lines), `rxTranslateGo`, verbatim blocks.

Cost today (example 116, `RUGAROO_CPUPROFILE`, 3.4 s total): `formatGo` 0.73 s cum, of which `go/parser` 0.11 s and
`go/printer` 0.21 s; `emitProgram` 0.37 s. **Speed is not the payoff**: dropping the parse saves ~3%. The payoff is structure.

Spike (scratchpad, stdlib only): an AST built with synthetic positions (one `token.File`, one fresh line per statement,
`NoPos` inside expressions) prints through `format.Node` with `//line` comments at column 1, in place. That was the
riskiest assumption; it holds.

## Design

1. **Positions.** One `posAlloc` per output file: a synthetic `token.File` with a line table; every statement, block
   brace and decl takes `next()` (a new line). Expressions stay `NoPos` (printed on their statement's line, as today).
   `//line` directives and `//nolint` are `ast.CommentGroup`s at allocated positions: a directive takes the line
   before its statement; a trailing `//nolint:gosec` takes the same line as its statement, after it, so gosec's
   adjusted-line match (decision 434, memory note on nolint coincidence) is unchanged. Blank lines are skipped lines.
2. **Statement builder** replaces `f.buf`: `type stmts struct{ list []ast.Stmt }` with a stack. Openers become
   structured calls (`f.ifStmt(cond, then, els func())`, `f.forRange(...)`, `f.switchStmt(...)`, `f.funcLit(...)`).
   Marks become list indices; `insertAt` a slice insert; `emittedSince` a length check (directives are no longer
   statements); probe swaps the builder as it swaps the buffer now.
3. **Expressions** gain `x ast.Expr` beside `code`. Constructors in one file (`gox.go`): `call`, `sel`, `idx`
   (generic instantiation via `IndexListExpr`), `lit`, `conv`, `assert`, `unary`, `binary`. `binary`/`unary`
   insert `ParenExpr` by precedence: **go/printer never adds parentheses**; today `goOperand` does it by reparsing.
4. **Bridge.** While both exist, `f.x(e)` returns `e.x`, or parses `e.code` with `goparser.ParseExpr` (counted;
   `RUGAROO_AST_FALLBACK=1` lists the sites). Skipped inside probes (`probeDepth > 0`): probe output is discarded.
   When the count reaches 0, `code` goes, except as a lazily printed string for warnings and debug reports.
5. **Hand Go as templates.** Each `%x{}` body and `prelude/go` file is parsed once per process (`sync.OnceValue` keyed
   by method), deep-copied per use (`astutil` is x/tools: write a ~60-line copier), and `self`/`other`/`Self`/`X`
   substituted by ident rewrite. Replaces `replaceIdent`, `selfWord`, `inlineOperator`'s splice.
6. **Imports.** `usedStdImports` relies on the parser's `Ident.Obj == nil` to tell `strings.Join` from a local
   named `strings`. Constructed idents never resolve. Rule instead: a selector on an ident that is a std package
   name and not a declared Go local (naming.go already keeps Ruby locals off Go keywords; extend it to the
   `stdImports` names, check with a test).

No new dependency (stdlib-only rule): `dave/dst` would solve comments but is rejected; synthetic positions suffice.
`printer.SourcePos` (auto `//line`) rejected: it writes `/*line*/` inside expressions and breaks decision 88/434 pinning.

## Stages (each lands on main green, small, one at a time)

Gate for every stage: `scripts/gen-compare OLD NEW` reports no difference (it already drops `//line` lines and
prelude offsets), `go test -short ./...` while iterating, `go test ./...` before commit, `TestCompileCost` and
rubocop `gen` time/memory no worse (no-cheap-build-regression). Byte-identical output is the contract until stage 5;
a stage that needs a diff is wrong.

| # | Stage | Scope | Exit |
|---|---|---|---|
| 0 | Harness (folded, 2026-12-20) | `gen-compare` as is is the gate through stage 4 (it already drops `//line`; stage 1 was also checked raw); `posAlloc` grows out of `goOut`'s line table (decision 587); `gox.go`, the precedence fuzz and `RUGAROO_AST_FALLBACK` land in stage 2 with their first caller, not before; `--ast` lands in stage 5. Originally: | `gen-compare --ast` (compare after parse + reprint, for stage 5); `RUGAROO_AST_FALLBACK` counter; `posAlloc` + `gox.go` with unit tests (precedence table vs `go/parser` round-trip, fuzz `binary`) | tests only |
| 1 | Units placed (done: decision 587) | emitProgram hands units to `goOut`; `formatGo` parses them in batches at their offsets with merged scope. Parsing during emit was tried and measured: +20-30% RSS, +5% wall (redo passes parsed too) | gen-compare 309/309; AST during emit moves to stage 2 |
| 2 | Statements are AST (revised 2026-12-20: closures put statement text inside `expr.code` and 20 `capture` sites paste statement text, so statements cannot go first alone. Order now: (a) `f.buf` is a `stmtList`, one item per write, marks are indices (done); (b) openers own their body as a child list, text leaves, rendering unchanged (done: `emit` reads each write's brace depth, so no call site changed; a block closed it did not open, or left open, panics outside probes); (c) leaves become nodes where a feature needs them; first: operator inlining reads prelude bodies as Go ASTs, operands as text leaves (decision 401 amended)) | `f.buf` → builder; 186 openers → structured calls; leaf `f.emit` lines → `ast.Stmt` via constructors, expressions through the bridge; buffer surgery → index ops; `//line`/`nolint` → comments | `f.buf` gone; stage 1's per-decl text parse gone for method bodies |
| 3 | Expressions are AST (started 2026-12-21: (a) a call's code is a node first: `callX`, `staticCallX`, `sendCall`, `directCall`, `containerCallX` build free-func calls with `goCall` (gox.go, text leaves for receiver, arguments and type arguments, rendered by concatenation, not go/printer), so `flatCall` and `flatLeafOpt` read the callee and rename `Array_Op_idx`/`Hash_Op_idx`/`Array___ZipViewEnum` on the node instead of `HasPrefix`/`CutPrefix`; gen-compare 309/309 and rubocop main.go identical; (b) `expr` carries the node beside `code`, valid while `code` is still its rendering (`node()`), and the statement checks of gen.go and `valueOf` ask the node whether the value is a call before falling back to `HasSuffix(code, ")")`: the node answers 53-71% of them on examples 005/064/116; (c) every `callX` path builds a node (method calls as selector calls, `any(r).(interface{...}).New`, wrapper self calls): 74-89%; then (d) `genDynCall`'s `rbDyn*` calls; (e) the bridge: `goX(e)` is the node, else the text parsed, so `endsCall`, `valueOf` (its paren scanner `wrapped` gone) and `raisesFirst` read only the tree, and `flagTwinCall` renames the callee and prepends `&stop` on the node instead of `strings.Replace`; the parse is not visible in example 116's profile; `dynamic_wrapper`'s body rewriting stays text until wrapper bodies are trees; (f) coercion returns nodes (`coerceX` and its helpers; `rbAs`, `any`, `Ref`, `Opt`, `OptOf`, assertions and conversions built around the value's own node; 34 `expr{code: f.coerce(...)}` sites keep the node), no gen-time cost on example 116; (g) values: `genExpr` gives any expression whose Go is one identifier (locals, temps, self, nil, constants) its node, and string, float, integer and symbol literals are built as literal nodes; (h) arguments: `genArgsX`/`coerceArgX` build each argument as a node, and `callX`, `staticCallX`, `freeCallN` and `methodCall` nest the receiver's and arguments' nodes, so a typed call is one tree down to its arguments' own trees (out-parameter rewrites and pins still replace an argument with text or a temp); (i) `node()` answers any identifier text itself, ivar paths are selector nodes (`ivarPathX`), and an inlined operator is its template tree: the node answers 89-94% of tree reads (`goX`) on examples 005/064/116; (j) the plain statement lines (`:=`, `=`, `_ =`, `return`, `var`, expression statements: 368 of the 1,018 `f.emit` sites) are built as `ast.Stmt` through `emitStmt`, and the stmtList item keeps the node beside its text; (k) block openers (`if`, `switch`, type switch, `for`, `for range`, `case`, `default`: 150 sites) are `IfStmt`/`SwitchStmt`/`TypeSwitchStmt`/`ForStmt`/`RangeStmt`/`CaseClause` nodes on the item that owns the body list, conditions the value's node or a text leaf; (m) an optional's dereference (`(*x)`, `x.v`) is a node (`derefOptX`, `withDeref`: 24 sites, the largest text bucket left, 2,240 of 7,657 reads); (n) a narrowed local's dereferenced view keeps its node on the `local` (`local.node`), so reads of it are nodes: 93-96% of tree reads on 005/064/116; (o) attr accessor and metaclass calls (`staticCallX`), `super` (`superModuleCall`), `Opt(...)`, `yield`'s `blk(...)` and `rbStrChanged` are nodes: 95-96% of tree reads; (l) the remaining single-line shapes (`:=`, `=`, `var`, `return`, calls and `panic`: 135 sites) the same way; the rest is a long tail of producers: block calls, `rbStrChanged`, `initialize`, temps) | by area, inspecting sites first: `expr_callcode` (CutPrefix family, `inlineOperator`, `flatLeafOpt`), `expr_gocode` (`pinnable`, `isSimpleGo`, `wrapped`, `valueOf`), literals/vars, coerce, args, untyped/dynamic, strbuf, pattern | fallback counter 0 over the suite; `code` field removed |
| 4 | Templates (done 2026-12-21: `%x{}` bodies are emitted verbatim and operator templates are trees since 3i; `specCopy`'s Self substitution is `substSelf` on the parsed copy, one print+parse fewer, `replaceIdent` gone) | `%x{}`/`prelude/go` parsed once, substituted on the AST | `replaceIdent`/regex substitution gone |
| 5 | Decl builders + cleanup | `c.w` sites that passes need (forwarders, dispatchers, tables) built natively; `tidyBraces` and text normalizers dropped | output may change layout only: gen-compare `--ast` clean, lint clean |

Stage 3 is most of the work (~1,500 sites); stages 0-2 are the risk. Stage 3 can stop part way: the bridge keeps the
compiler working with any mix, so areas convert when a feature needs them.

## Status (2026-12-22)

Stages 0-5 are on main, each byte-identical under `scripts/gen-compare` (309 inputs) with the full suite green.
Every declaration emitter builds nodes (`decl_ast.go`); method bodies and declarations are printed by go/printer.

Cleanup stage so far (6a-6m, 7b, 7c, 8, 9):

- 6a: Marshal's tables are nodes. The placer parses every expression a generator still wrote as text (`leafX`,
  `stmts_text.go`), so the tree go/printer gets holds 2-40 text leaves per program, down from about 12,000.
- 6b, 6c: 203 variables, 46 function results and 47 parameters that held a Go expression as a `string` hold an
  `ast.Expr`. A rewriter did it (a throwaway test in the compiler package, since it needs `goRender`): it turns a
  `Sprintf` or concatenation into builder calls only when the template's tree renders to the same text, wraps the uses
  that still read text in `goRender`, parses text where it enters (`goExpr`), and cancels the pairs that meet.
  It has no way to tell Go from other text that parses as Go (a path, Ruby source, a key): 13 files are on its skip
  list. A later run found only format verbs and signature text, so the rest was done by hand.
- 6d-6g: by file group, in parallel worktrees (two agents at a time, each gated by gen-compare, merged one at a time
  and gated again together): conditions, pattern matching, rescue tests and Method values; the expression generators'
  argument lists (`[]ast.Expr`) and one-line func literals (`lineLit`, `blockLit`); adapters, enumerators and class
  descriptors; in-place String edits and out-parameters.
- 6f, 6h: the text wrappers the file split had left (`genCond`, `narrowIsA`, `markerIsA`, `truthiness`, `anyArgs`,
  `pinSimple`, `eltsOf`) are gone; "can this be evaluated twice" is asked of the node (`isSimpleX`). The hand renderer
  writes a func literal's nested statements whole and a block literal one statement per line: a method body's line
  budget counts its text's newlines, so a literal built as a block has to render as one.

- 6i-6l: `narrowInfo.code`/`view`, `expr.view` and `local.view` are nodes. A block is closed with
  `f.closeBlock()` and an else opened with `f.elseBlock()`; the closer of a func-literal opener comes from its node.
  `f.emit` is left in `gen.go`'s own helpers and the else-if replay (7 calls, from 183).
- Dynamic wrapper bodies were made statement trees (3df22caf) and put back as text (6l): a tree per wrapper means a
  parse, tree rewrites and a rendering for the sharing key for every class and name, where the text path compares
  strings and parses only the bodies it emits. Code generation of object_test went 13.8 s to 19.8 s (16.9 s with a
  hand-rendered key). They stay text until emission; the tree version is in history for a design that does not pay per
  wrapper (a key that does not need the rewritten body, or bodies built once per owner).

- 6m: string checks on a rendered node read the node (`srcIs`, `sameSrc`, `pinnableX`, `bareLitX`), falling back
  to the rendering only where the node's kind does not settle it; `goExpr(x.src())` is `reparsed(e)`; about 15
  templates and 17 helpers went from text to nodes. `goRender` 77 to 49 occurrences, `.src()` 105 to 13; code
  generation about 3% faster (two per-call renderings of the argument list gone).
- 7b: the pruned program is printed one `token.File` at a time (decision 587, "Printing"). Found on the way: printed
  as one file, comments of the files parsed after the main text landed inside `main`, so `main`'s calls were mapped
  to prelude lines. That predates this work; the fix changed 215 of 309 outputs in comments only, and is the one
  stage whose gate was the suite and a comment-stripped compare, not gen-compare.

Still text after 6m (non-test files): `goRender` 49 and `.src()` 13 occurrences, of which about 49 are text by
design (the renderer itself, messages, debug reports, map keys, package var text, names, token scans) and 5 are
convertible (two spread leaves, `atConstraint`, two in `expr_proc.go`); `f.emit` 7.

- The block tree is still read from the brace depth of each statement's text (`stmtList.push`), so `emitStmtIn`
  renders every statement it is given (2.4% of code generation on 116_cuba_web). A method's text is also read for its
  line budget, the `self` scan and probes, so rendering it only on demand means moving each of those to the tree.
- Go type names (`goType` returns text) and func signature text.
- Dynamic wrapper bodies (above), and the fixed Go in `dynamic_rt.go` (`dynEachHead`, `dynEachFuncs`), which could
  move to `prelude/go`.
- Seven pass-through writes: prelude Go files, `//line`, the header, package vars, the regexp helpers, the Marshal code.
- Units that reach the output as text and are parsed there: the prelude's Go files and the pass-throughs above, a
  declaration holding a text leaf that does not parse as a type list, two direct writes (`emit_class.go` bridges,
  `emit_adapters.go`) and the Marshal code. `funcHead` parses each signature's text (1.7% of code generation).

7c, done: declarations built as nodes reach `goOut` as nodes (decision 587, "Node units") and are printed once, in
the final per-chunk print; `emitNext`'s tails the same. A marker in `c.out` stands for each node, so code that
saves, restores or discards `c.out` (probes, the redo pass) is unchanged and nothing is placed for output that is
thrown away. Each run of node units is placed in one `token.File`, deep-copied (built trees share nodes, and an
unplaced token needs a valid position for `End()`), and resolved by `resolve.go`. Share of code generation on
stdlib_test: `printDeclNode` 8.1% to 0.4%, `printFunc` 3.7% to nothing, `goOut.parse` 3.2% to 0.6%; placing,
copying and resolving cost 4.1%.

| code generation, median of 5 | before 7c | after | |
|---|---|---|---|
| object_test | 13.3 s | 11.5 s | -13% |
| stdlib_test | 6.45 s | 5.49 s | -15% |
| 116_cuba_web | 4.39 s | 3.63 s | -17% |
| 005_word_count | 511 ms | 432 ms | -15% |

Peak RSS: object_test +4%, stdlib_test +3%, 116_cuba_web -3%.

Stages 8 and 9, done: the statement buffer's blocks come from the emit calls (`pushNode`, typed segments for
closers and else), and a statement's text is rendered only when something reads it; `fctx.emit`, `braceDepth` and
the line buffer are gone. Signatures are built from parts, each type's text parsed once per compile
(`Compiler.typeNode`, copies handed out); forwarders pass one identifier per argument, so no declaration is
written to the output as text and the text fallback fell from 1,620 declarations to 0 on stdlib_test.

Against the text compiler (the commit before stage 0), after stages 8 and 9, code generation was 1-12% slower
(object_test 10.0 s to 11.1 s, 005_word_count 380 ms to 426 ms) and peak RSS on object_test 1190 MB to 1420 MB. The
gap was allocation, not work: on 005_word_count the compile's own CPU was lower than the text compiler's and the
difference was the runtime mapping fresh heap (`madvise` under `allocSpan`); bytes allocated were up 12-26% and
allocations 27-43%.

The allocation batch (14 commits, each with its numbers in its message) took object_test from 5403 MB and 96.8 M
allocations to about 3900 MB and 72 M (the text compiler: 4271 MB, 67.5 M):

- statement side: the renderer appends to one buffer and wrapper bodies render into a reused scratch; `stmtItem`
  104 to 56 bytes; one `fctx` reused for every wrapper body (the largest single cut, 524 MB); the most-used names,
  digits and `len(args)` are one shared node each (nothing writes to an unplaced node before the output stage's
  copy); a call and its argument list are one allocation; heads built from parts.
- output side: a node unit is copied once and placed in place, not copied by the placer and again by the cloner;
  the resolver keeps one name stack per identifier instead of a scope map per block and replaces the parser's own
  resolution pass for text batches; the placer reuses its line-table scratch; `publicEntries` is an iterator.

| code generation, median of 5 | text | before the batch | after | against text |
|---|---|---|---|---|
| object_test | 10.01 s | 10.97 s | 10.26 s | +2.5% |
| stdlib_test | 4.65 s | 5.11 s | 4.84 s | +4% |
| 116_cuba_web | 3.29 s | 3.46 s | 3.39 s | +3% |
| 005_word_count | 385 ms | 424 ms | 414 ms | +7% (29 ms) |

Peak RSS on object_test: text 1160-1245 MB, before 1420 MB, after 1080-1180 MB.

What is left of the gap is the node count itself (14% more allocations than text on object_test). Tried and
dropped for showing nothing in time: a non-allocating ancestor check (`Class.allAncestors` is 14% of allocation
counts in both compilers), stack buffers for the renderers (worse), sharing more names. Not attempted: parsing the
prelude's Go lazily (005_word_count parses 3,242 declarations to keep 521, about 12% of its allocation, in both
compilers), which needs the pruner's index to work without parsed declarations. Measured later and dropped: at most
25 ms per compile (`codegen-on-trees-2026-12.md`).

Text by design, not to be converted: Go type names (`goType`), wrapper bodies until emission, messages, map keys,
package var text, the prelude's Go files.

Timing gate: a merge is checked for code-generation time too (medians of 5 on object_test and stdlib_test against
the commit before), since gen-compare cannot see a slowdown; 6j would have been caught before it reached main.

## Risks

- **Churn vs a fast-moving main** (~5 decisions/day). A long branch will not merge. Hence the bridge and byte-identical
  stages: each area is one short PR-sized commit.
- **Compile time/memory at scale.** rubocop's main.go is 113.7 MB / 217k funcs. Today the whole file is parsed into an
  AST anyway, so the peak is similar; probes must stay node-free (bridge skips them). Measure stage 1 and 2 on rubocop.
- **Layout drift** (blank lines, multi-line literals) shows up in `whitespace` lint on generated code; positions decide it.
- **Obj resolution**: `Ident.Obj` is read by format.go (imports), prune.go and inline_blockloop.go. Constructed
  idents have none; those passes need a resolver of their own (scope walk per FuncDecl) before stage 2.
- **Parens**: one missing `ParenExpr` is a silent semantic change; `gox` round-trip fuzz is the check.

## Decision

Stage 1 adds a decision (next free number): "Codegen output is `go/ast`; text is parsed at the decl boundary until
built natively; output stays byte-identical per stage." Amend decision 49 (pruning) and 88/434 (positions) with see-also
pointers when stage 2 moves `//line` to comments.
