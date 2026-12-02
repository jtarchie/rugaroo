# Where compiled functions come from, 2026-12-01

Measured on main e0fb28de, from `go tool nm -size` of each program's compiled archive (`go list -export`, `-gcflags='-l -dwarf=false'`) against its generated main.go. Scripts were in the session scratchpad (`causes.py`, `bodyless.py`, `syn.py`); the method is in each paragraph.

## 116_cuba_web: 10,354 functions written, 29,420 compiled

A compiled text symbol is "written" when main.go declares that receiver and method, a "promoted wrapper" when it is a method on a main type that main.go does not declare (Go generates one per inherited method of an embedded `super_Foo_`), a "generic copy" when its name holds type arguments.

| cause | functions | code bytes |
|---|---|---|
| generic copies | 8,790 (30%) | 34% |
| class objects (`X_Meta`): written methods | 3,828 (13%) | 12.5% |
| class objects: promoted wrappers | 3,784 (13%) | 3.4% |
| instance types: promoted wrappers | 4,372 (15%) | 6.6% |
| instance types: written methods | 4,599 (16%) | 17.5% |
| free functions | 1,580 (5%) | 17.8% |
| std generic copies and other non-main | 1,802 (6%) | 5.0% |
| closures | 593 (2%) | 2.4% |

Of 425 class objects, 414 carry only the standard set: `Name`, `ToS`, `Inspect` (a constant string each), `_ClassID`, `_Desc`, `_Consts`, `Op_eq`, and for most `New` and `DynNew`.

## One Go type or many: a synthetic test

425 class objects, 7 constant methods each, every one converted to an interface (cache miss, `-l`, no DWARF):

| shape | compile CPU | archive |
|---|---|---|
| a type per class with its own methods (today) | 0.78 s | 6.7 MB |
| a type per class embedding a base that has the methods | 0.64 s | 6.5 MB |
| one shared type, the data in fields | 0.23 s | 1.0 MB |

Embedding a base does not help: the promoted wrappers cost what the methods did. Only fewer Go types does.

## Classes that add nothing to their superclass

A class with no methods, ivars, includes, singleton defs, extends or delegations of its own (`class Errno::ENOENT < SystemCallError; end`), counted in the compiler before emit; the share is every compiled symbol naming the class's type or its `_Meta`.

| program | such classes | compiled functions | code bytes | data bytes |
|---|---|---|---|---|
| 116_cuba_web | 182 | 5,878 of 29,420 (20%) | 12% | 25% |
| testdata/test/object_test.rb | 135 | 4,144 of 63,492 (7%) | 3% | 8% |
| strbuf_gem_kramdown_output | 74 | 2,479 of 30,551 (8%) | 4% | 11% |

These are upper bounds for giving such classes no Go type of their own (an instance of the superclass's type that carries its class). It changes how `rescue`, `is_a?` and the dispatch type switches match (1,313 `case *X_Meta` arms in cuba alone), and the pruner drops a dead class's arm today because the arm waits on the Go type being kept.

Not done: pricing either change in seconds on a real build, and counting which class objects have no singleton method anywhere in their ancestry (the ones that could share a type).

## Compiled and then dropped by the linker

Text symbols of the compiled archive that are absent from the linked binary (`go tool nm` of both, unique names, `-l`), by the same categories:

| | 116_cuba_web compiled | dead | object_test compiled | dead |
|---|---|---|---|---|
| promoted wrappers, instance types | 5,617 | 4,746 (84%) | 7,792 | 5,985 (77%) |
| promoted wrappers, class objects | 2,512 | 1,237 (49%) | 4,537 | 2,891 (64%) |
| generic copies | 5,569 | 2,904 (52%) | 12,306 | 5,258 (43%) |
| written methods, instance types | 4,593 | 763 (17%) | 9,136 | 3,002 (33%) |
| written methods, class objects | 3,828 | 164 (4%) | 7,728 | 885 (11%) |
| written free funcs | 1,580 | 117 (7%) | 4,954 | 464 (9%) |
| all | 24,397 | 10,110 (41%) | 47,639 | 18,730 (39%) |

Two readings:

- **Embedding.** Go compiles a wrapper for every method a struct inherits through an embedded `super_Foo_`, and the linker keeps one in six on instance types. A named field in place of the embedded one promotes nothing; the generator would write a forwarder only for the names a class must answer. Upper bound: 5,983 of 24,397 compiled functions in cuba (25%), 8,876 of 47,639 in object_test (19%). They are small: promoted wrappers are 10% of cuba's code bytes, and in the synthetic test a wrapper cost what a one-line method did (about 0.2 ms of compile CPU), so the time is nearer 6-8% than 25%. The October prototype that saved 1.7k predates the type-switch dispatch of decisions 212-214.
- **Methods on generic types.** Go compiles every method of a generic type for each type argument, called or not. Cuba's 2,991 dead generic copies: `Tuple2` 810, `Array` 730 (about 29 methods for each of 46 element types: `rbSize`, `Each`, `ToS`, `rbFrozen`, `Op_eq`, `Inspect`, `Hash`, `EqlQ`, `_ToAny`, `_Make`, `_Len`, ...), `Hash` 245. A free generic function is compiled only for the type arguments that call it (decision 211 did this for most of Array). These are full-size functions, not wrappers.

Our own inlining would not reduce the count: these functions exist because a type's method set or an interface needs them, not because a call site does, and Go's inliner is 0.8 s of cuba's 7.8 s build (the test lanes already pass `-l`).

## Function count is not compile cost (later the same day)

Three checks, each of which lowered an estimate made from counts:

- **Promoted wrappers are mostly required.** `go/types` over the generated Go: of the methods a struct gets by promotion, 74% (cuba: 2,866 of 3,881) and 75% (object_test: 4,892 of 6,560) are declared by a named interface the type implements. A named field in place of the embedded one (a one-line change in `emitRootFields`, tried behind an environment switch: 150 `go build` errors on 005_word_count, every one a missing `_Parent()` accessor or an ancestor interface no longer satisfied) would have the generator write those back as forwarders and save about a quarter of the wrappers, as the October prototype found. Not pursued.
- **Most linker-dead "types" are interfaces.** Go compiles a wrapper `FooI.M` for every method of every named interface: 4,237 in cuba (17% of compiled functions, 10% of code bytes; 84 survive linking, the method expressions of decision 122), 5,702 in object_test (12%, 7%; 334 survive). A synthetic program (400 interfaces of 10 methods, each used in an assertion and a method expression): named 4,810 compiled functions and 0.86 s of CPU, declared as aliases of interface literals 810 functions and 0.87 s, with a larger archive (9.6 against 6.7 MB: the literal is each type's name). The wrappers are close to free, and a recursive alias (`type A = interface{ M() A }`) does not compile. Not pursued.
- **The compiler's own profile** (`go build -gcflags=-cpuprofile=f`, cuba, 14.9 s): `runtime.madvise` 30%, `gcBgMarkWorker` 19%, `mallocgc` 15% (overlapping), `ssagen.Compile` 33% (`ssa.Compile` 22%), noder and types2 under 10%, writing types and itabs 3%. `GOGC` for the build is in decision 544's amendment.

What is left that is real code: generic copies (34% of cuba's code bytes) and written bodies. Of cuba's 2,991 linker-dead generic copies, 1,387 are methods a `_Any` interface declares (`Array`, `Hash`, tuples: the dynamic-call protocol every instantiation carries), 136 are methods no interface declares, 1,468 are free generic functions those dead methods instantiate. Emitting the protocol only for element types the type graph sees boxed, as type-switch arms (decision 214's form), is the open idea; in brew every Array shape could be held untyped (decision 235's analysis), so the gain depends on the program.

## GC settings for the build, and what the compiler allocates

A grid over the `go build` child's settings, two cache-miss builds each, load average 7-12 (differences under 10% are noise). CPU is user + sys:

| setting | cuba CPU | cuba RSS | object_test CPU | object_test wall | object_test RSS |
|---|---|---|---|---|---|
| `GOGC=100` (default) | 19.5 s | 1.1 GB | 50.8 s | 25.2 s | 2.5 GB |
| `GOGC=200` | 16.5 s | 1.4 GB | 39.5 s | 16.1 s | 3.0 GB |
| `GOGC=400` | 15.8 s | 1.7 GB | 35.7 s | 16.4 s | 3.4 GB |
| `GOGC=800` | 15.5 s | 2.0 GB | 38.5 s | 18.8 s | 3.7 GB |
| `GOGC=1600` | 15.6 s | 2.1 GB | 35.9 s | 17.1 s | 4.0 GB |
| `GOGC=off` | 15.3 s | 2.9 GB | 31.3 s | 14.7 s | 4.5 GB |
| `GOGC=off GOMEMLIMIT=2GiB` | 16.8 s | 2.1 GB | 46.2 s | 18.9 s | 2.3 GB |
| `GOGC=off GOMEMLIMIT=4GiB` | 15.6 s | 2.9 GB | 34.7 s | 16.8 s | 4.1 GB |
| `GOGC=400 GOMEMLIMIT=2GiB` | 17.4 s | 1.7 GB | 40.0 s | 14.8 s | 2.3 GB |

400 is at the knee; off is 3-12% better for 4.5 GB a build, which ten parallel builds cannot have on 32 GB; a limit that binds is worse than no limit.

The compiler's allocation profile on cuba (`-gcflags=-memprofile=f`; the file is the legacy text format with runtime addresses, so `go tool pprof` mis-symbolizes it on darwin: aggregate its own `#` frame lines instead). By the first compiler frame's phase: SSA passes 39%, writing unified IR 19%, generating machine code 18%, types2 10%, type descriptors and itabs 5.5%, reading IR 3.4%. Top allocators: `strings.Builder.WriteString` 10.6% (the unified IR export), `ssa.(*Cache).allocLimitSlice` 6.6%, `obj.(*Link).NumberSyms` 6.2%, `ssa.(*regAllocState).init` 5.7%, `types2.(*Checker).later` 5.1%, `ssa.(*Func).setHome` 4.9%, `ssa.(*stackAllocState).init` 4.4%. Nothing pathological: the ordinary pipeline, over 97k lines and 24k functions in one package, with the whole package's types and IR live while it runs.

## Generic copies the binary does not hold: the bound on per-element-type dynamic support

Compiled generic copies (a text symbol whose name holds type arguments) absent from the linked binary, as a share of all compiled code:

| program | generic copies (functions / bytes) | not in the binary (functions / bytes) | Array element types, with no method linked | Hash |
|---|---|---|---|---|
| 116_cuba_web | 24% / 25% | 12% / 12% | 46, 23 | 28, 6 |
| testdata/test/object_test.rb | 27% / 26% | 11% / 10% | 151, 23 | 35, 6 |
| strbuf_gem_kramdown_output | 32% / 24% | 7% / 3% | 56, 1 | 25, 0 |
| testdata/test/string_test.rb | 36% / 31% | 13% / 9% | 69, 1 | 25, 0 |

So emitting the dynamic-call protocol only for element types that reach an untyped value could remove at most 3-12% of compiled code, and less in practice (the linker's test is finer than a rule the generator could apply). Where an element type is dead outright, the whole type is: 23 of cuba's 46 Array element types have no method in the binary.

## The dead code is ours, and off-the-shelf analyses do not find it

Compiled code the linker drops, by bytes: 116_cuba_web 30% (methods and free functions we write 6.8%, generic copies 11.3%, wrappers Go generates 11.1%), object_test 31% (13.7%, 9.5%, 7.6%), string_test 41% (26.4%, 9.0%, 4.8%). By origin (the `//line` before each declaration), string_test's dead written code is prelude Ruby methods and the tables built from them (25.1% of all compiled code: `rbMLoadObjGen`, `rbResponds_byName`, `Encoding::Converter`, `Etc::Passwd`), object_test's 6.2% prelude, 4.5% the test's own classes (`_Ivars`, `_IvarSet`, `Op_idxSet`), 2.4% Go helpers.

Two existing analyses, on string_test's generated Go (2,326 written functions dead at link):

- `unused` (honnef.co/go/tools, run alone through golangci-lint): 111 findings, nearly all struct fields; object_test 45. 19 s and 72 s. A method that satisfies any interface counts as used.
- `deadcode` (golang.org/x/tools/cmd/deadcode, RTA over SSA): 359 functions, 263 of them among the linker's 2,326 (0.6% of compiled code against 26.4%). 3 s. RTA keeps every exported method of a type converted to an interface, for reflection; our methods are exported and the program has no reflection.

So the rule that finds this code is the linker's own: a method is live when reachable code calls it directly, or calls an interface method of its name and signature while its type is converted to an interface; exported methods are not roots. The pruner (decision 49) matches names unscoped, which keeps a callee for every same-named method anywhere.

Go 1.28 (golang/go#56718, CL 856943, "avoid compiling duplicate generic instantiations") stops a package recompiling instantiations its imports already hold: the cost that made a shared prelude package unprofitable in October. Every method of a generic type per type argument (golang/go#70511) is called a separate root cause there and is not scheduled. Redo the package-split prototype on 1.28.

## The linker's rule as a pass over the generated Go: works, does not pay in the suite (2026-12-02)

Two prototypes, built and attacked by separate agents.

- **Type-scoped reach on the Ruby side** (branch `worktree-agent-a25d1150502d920b2`). The type graph only types non-prelude methods, so prelude-to-prelude calls, where the dead code hangs, have no receiver types; reach had to be read from the rendered Go instead. It stubbed 19.2% of string_test's compiled code but 0.1-2.9% of the other large programs, needed 19 rules (five without a principled form), recompiled most programs 2-5 times, and a missed edge is a run-time `rugaroo: pruned`. Not kept.
- **The linker's rule on the pruned Go** (`internal/compiler/linkdce.go`, local branch `dce/linker`: seven commits on main 770c632e, behind `RUGAROO_LINKER_DCE`). `go/types` over the final text; a method is live when reachable code calls it directly, or calls an interface method of its name and signature while its type is held; dead methods keep their declaration over `panic("rugaroo: pruned")` (a linker-dropped method still satisfies a run-time interface check, verified), dead free functions are deleted. After an adversarial review (no program differed from MRI: 55 minitest files, 11 examples, about 4,500 ruby/spec examples; but 10 of 71 programs had methods stubbed that the linker keeps, through generic dictionaries and the method types of asserted interfaces) and a second round, `scripts/linker-dead --check` is clean on all 71 programs over 1 MB, median 11.0% of compiled code removed or stubbed (56 at 5% or more, max 34.8%). Programs that hand values to go-yaml or wazero get nothing and return early at no cost. Per program, quiet machine: string_test 20.7% removed, gen +1.2 s CPU, `go build` 15.1 → 11.7 s; object_test 10.7%, +2.6 s, 32.6 → 29.2 s; 116_cuba_web 5.9%, +1.5 s, 14.6 → 12.3 s.

On the whole `go test -short` suite (pass turned on in `TestMain`), two runs each way, load average 7-108 from another session:

| | pass off | pass on |
|---|---|---|
| everything rebuilds: wall | 327.6, 303.2 s | 366.5, 330.4 s |
| everything rebuilds: CPU | 2,027, 1,914 s | 2,108, 2,058 s |
| nothing changed: wall | 131.0, 112.3 s | 183.6, 153.0 s |
| nothing changed: CPU | 757, 724 s | 995, 857 s |

The pass runs on every compile, and the compile runs even when the pass cache then skips the build; where builds do happen, `-short` already builds with `-l` and no `-race`, so most programs save less than the pass costs. Not enabled. Where it could still pay: the plain lane's and `rugaroo build`'s default (inlined) builds of large programs, unmeasured; and only once the pass's own cost is cached, since its input is the pruned Go.
