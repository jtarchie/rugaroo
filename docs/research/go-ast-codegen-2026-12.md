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

Cleanup stage so far (6a-6l, same gate):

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

Still text, measured after 6l (non-test files): `goRender` 78, `.src()` 98, `f.emit` 7, `strings.Join` 173,
`fmt.Sprintf` 341 (most of the last two are type and signature text, names and messages, not expressions).

- The block tree is still read from the brace depth of each statement's text (`stmtList.push`), so `emitStmtIn`
  renders every statement it is given (2.4% of code generation on 116_cuba_web). A method's text is also read for its
  line budget, the `self` scan and probes, so rendering it only on demand means moving each of those to the tree.
- Go type names (`goType` returns text) and func signature text.
- Dynamic wrapper bodies (above), and the fixed Go in `dynamic_rt.go` (`dynEachHead`, `dynEachFuncs`), which could
  move to `prelude/go` (reorders the output, so that step is gated by the suite, not gen-compare).
- Seven pass-through writes: prelude Go files, `//line`, the header, package vars, the regexp helpers, the Marshal code.
- The output stage: each function is printed, the text parsed again in batches (`goOut`), pruned, and printed a
  second time. That is the largest round trip left: about 12% of code generation (first print 8%, parse 4%).

Next (stage 7): the output stage holds nodes. Its blocker was the parser's name resolution, which the pruner
(`Ident.Obj`, `Obj.Decl`, `Obj.Kind`), the import scan and the block-loop inliner read. `resolve.go` now does that
resolution on any tree: it agrees with go/parser on every identifier of every prelude Go file (`TestResolve`) and on
all but 1-2 of 170,000-470,000 identifiers of a generated program, those being a batch artifact of today's parse (a
composite-literal key named like a type another batch declares). What is left to design:

- Positions. The pruner compares positions in one space and removes comments by range; go/printer decides blank
  lines between declarations from line numbers. The placer gives each function its own synthetic file, so lines
  restart per function: either print kept declarations one at a time with separators computed as the text layout
  has them today, or lay every declaration out in one line space after pruning.
- Text units that stay text (prelude Go files, package vars, `%x{}` bodies) keep going through the parser, in the
  same position space.
- The 2-40 text leaves per program the placer could not parse have to be nodes first: the resolver sees a leaf as
  one identifier.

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
