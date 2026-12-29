# What is left in the output (2026-12-27)

Research after decision 597, on `examples/116_cuba_web` (102,312 lines before the first item below landed). Measured by script or in a scratch copy unless marked otherwise. Nothing here is a decision.

## 1. One computed `const_get` keeps about 27% of the program

`rackup/handler.rb:22,34` call `const_get(x, false)` with a computed name. That reaches `rbConstLookup` (`prelude/go/module.go`), which names `Object_class`, whose constant table names every top-level constant. Overriding the two methods in a scratch copy of the example: 102,312 -> 74,627 lines, stripped binary 16.98 -> 14.41 MB, output still MRI's.

The rule would be: `const_get(x, false)` on a known module reads that module's table only. It holds for a Symbol. A String may be `"::Foo"`, which MRI resolves from Object even with `false`, so the compiler must prove no String arrives. On line 22 `klass` is untyped because the method assigns it again; its type on entry would have to be known. Amends 28, 49, 169. Of 20 other examples none has the same cause (064 keeps its tables through `constants`).

## 2. `throw` keeps Ractor's deep copy

`rbCatches` names the `Ractor` type, whose `<<` reaches `rbRactorCopy` and so every `_Copy`. About 3,800 lines once item 1 is in (simulated).

## 3. `DynNew` and `DynException`

77% of the untyped wrappers' lines. The arms for subclasses, which `self` can never be, are gone (2,490 lines). Folding identical bodies into class-ID arms would save about 4,300 lines and 371 functions more (measured by rewriting the Go; it built and matched MRI). It needs decision 505 amended, and a microbenchmark of an untyped `klass.new` first. Better gem signatures save only about 700 lines.

## 4. Ruby calling Go packages

The reverse of library mode. `rugaroo bind net/url` would read Go types once and write a Ruby file to check in: a module per package, `#:` types, a `# @go` line naming the function, and a body that raises on MRI unless replaced with real Ruby. `gen` reads only that file, so it still needs no `go` command. `(T, error)` returns T or raises `Go::Error`; several results are a tuple; structs would be opaque handles. A prototype with four bodies written by hand built and ran, `rescue Go::Error` included. 317 of 507 functions in 19 standard packages need only plain types, but `net/http` is 4 of 45, so handles decide how useful it is.

## Bug found, not fixed

A class under a Hash subclass (`class A < Hash; end; class B < A; end`) can generate Go that does not compile (`undefined: V`) when enough Hash methods are reached; seen by adding one to `testdata/test/hash_test.rb`.
