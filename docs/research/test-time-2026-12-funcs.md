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
