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
