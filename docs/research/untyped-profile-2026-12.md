# What untyped receivers hold at run time, 2026-12-31

The question: can a run of a program that still has untyped values tell us which inference rule is missing?
Yes. `scripts/untyped-profile` builds a program with `RUGAROO_DYN_COUNT=types`, runs it, and joins the types each
dynamic call site saw to the root `RUGAROO_UNTYPED_REPORT` gives that site.

A type seen in one run is evidence, not proof: another input may pass another class. The profile ranks where to look
and never feeds the compiler.

It counts what goes through `dynHit`: an untyped `x.keys`, `x.values` or `x.to_a` (`dynContainerCall`, decision 232) is not in it.

## Seven gem programs (base 8130d146)

Share of dynamic calls run at a site whose receivers had one type, that type or nil, or several:

| program | sites run | dynamic calls | one | nil + one | many |
|---|---|---|---|---|---|
| benchmarks/kramdown | 190 | 908,458 | 97.3% | - | 2.7% |
| benchmarks/liquid | 185 | 2,500,603 | 81.1% | 0.0% | 18.8% |
| 116_cuba_web | 28 | 102 | 100.0% | - | - |
| 145_sinatra_web | 297 | 9,851 | 50.0% | - | 50.0% |
| 146_sidekiq | 371 | 2,330 | 93.7% | 0.2% | 6.1% |
| 147_roda_web | 103 | 363 | 94.2% | - | 5.8% |
| 149_faraday | 156 | 630 | 90.5% | - | 9.5% |

120_pairing_heap has no dynamic call. Sinatra's "many" is Mustermann's syntax tree, whose nodes are many classes.

## What leaves them untyped

One-type sites by cause, as the mean of each program's share. These are ceilings: the calls behind a cause, not
what a rule was measured to remove. Cuba and Roda make few calls, so their shares are coarse.

| cause | mean | where |
|---|---|---|
| an attribute or ivar declared untyped (a gem's .rbs, an annotation) | 9.3% | cuba 46%, roda 14% |
| a gem module's ivar, laid out untyped (decision 147) | 6.5% | roda 23%, sidekiq 21% |
| an open `{}` or `[]` with no element type | 5.4% | kramdown 27%, roda 7% |
| a parameter only dynamic calls reach | 5.2% | sidekiq 12%, liquid 11%, sinatra 7%, faraday 6% |
| liquid's `Template#render` context (`case args.first when T`, then `args.shift`) | 4.6% | liquid 32% |
| kramdown's `@tree`, saved in a mixed Array and an options Hash | 4.0% | kramdown 28% |

The last two causes are read from the flow trace and the gem's source; no rule was tried.

## The first rule from it

Decision 640 types a gem module's ivars from the solve. Roda's dynamic calls went from 363 to 283, Faraday's from 630
to 621. Sidekiq's barely moved, although its share of the cause was 21%: redis-client's `@config` is untyped where it
arrives, not where it is stored. So a cause's share is a ceiling, and the flow trace (`RUGAROO_TYPEGRAPH_SHOW`) is the
next step before a rule. The trace also found a gap the ranking did not name: a `class X < Hash` had no type arguments
in the graph.

## The second rule

Decision 641 types a gem's `@@x = {}` from what its methods store. kramdown's dynamic calls went from about 908,000 to
671,848 (-26%), the whole share the ranking gave `@parsers`. The aim is better typed
Go, not only speed: a typed receiver is a direct call the Go compiler checks, and its result types what comes after it.
Run time did not change here, as a dynamic call that finds its class in the switch is cheap. Two parameters now
hold 66% of the rest: `add_text(tree)` and `update_tree(element)`, both always a `Kramdown::Element`.

## Rank by sites, not calls

Calls run favour a hot loop; the aim is typed code. So `scripts/untyped-profile` now ranks by the call sites that saw one
type, over every program (`--by calls` is the old order). What leads then is a cause the first table missed: a module
or base class that reads an ivar only its includer or subclass sets, which is read by name and untyped (decisions 324,
330). The report labels 198 static sites so, but that count is too high: it says the same of a field an
`attr_accessor` left untyped (Sinatra's `@request`, 71 sites; Faraday's `@options`). The true ones are about 110:
Sidekiq 63, kramdown 44.

Decision 643 types them where every holder's field agrees: kramdown's sites went from 744 to 683. Sidekiq's stay, as its
`@config` really is one of two classes.

Decision 644 is the `attr_accessor` cause: Sinatra 1618 -> 1545 sites, Faraday 714 -> 708. A field typed for the first
time runs code that was only ever dynamic before: it exposed a `&block` of nil passed on as a block, so each rule needs
the examples' output checked against MRI and not only the count.

Decision 647 is about 618's mutable Strings, the largest rise since v0.3.0: a gem's new String stays typed while one
local alone holds it, and an untyped value tested for String is read directly. Sinatra 1544 -> 1515, Faraday 708 -> 690,
kramdown 683 -> 649, Roda 513 -> 507.

Tried and dropped: applying decision 392 (values read back out of a container do not type an ivar) in the type graph as
well as in discovery. No site was typed, and the graph disagreed with code generation on more calls.
