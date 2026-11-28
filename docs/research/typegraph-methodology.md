# Type graph: methods used, and what each bought

A running log of how the type graph (`internal/compiler/typegraph.go`) is being built into the inference engine, kept
so the techniques can be compared later with how other compilers work (the Go compiler was named). Results and numbers
are in `typegraph-spike-2026-11.md`; this file is the how.

## The engine

- **Slots, not nodes.** One slot for each thing whose type is decided by flow: a parameter typed from use (static
  uses and dynamic uses kept apart), a method's return, a local, an ivar (one slot down a class hierarchy), what a
  method yields at each position, a value constant. Expressions have no slot: they are recomputed from slots.
- **Observers and a work list.** Evaluating a method reads slots and writes slots. Each read registers the method as
  that slot's reader; a slot that changes puts its readers back on the list. The list runs to empty. This is Crystal's
  binding graph at method granularity.
- **Monotone joins.** A slot only goes up: nothing, a type, a wider type, untyped. A slot changed more than 40 times
  goes to untyped, which bounds the run.
- **Two phases instead of rounds.** While solving, a value nothing has typed yet is "not known" and neither types nor
  untypes what it reaches (an empty `[]`, a local only nil so far). When the list is empty the graph is marked
  settled, what is still not known becomes untyped, and the list runs once more. Soundness lives in the second phase:
  a value with no type is untyped, never skipped.
- **Types only.** No Go text, no trial compilation. Rubocop's 18,000 methods solve in about 1.5 s; the rounds'
  inference, which is code generation in probe mode, took about 5 minutes.
- **A repair loop for what types alone cannot know.** Code generation is still the judge of what Go can express. A
  method that does not compile under the graph's types has its parameters marked untyped, the graph is solved again
  and the program compiled again. It fired once on kramdown (1 parameter) and once on rubocop (11).

## Finding what is wrong, fastest check first

Each step was added when the one below it was too slow.

1. **Agreement report** (`RUGAROO_TYPEGRAPH=1`): of the slots the rounds typed, how many the graph types the same.
   Seconds on small programs. Good for trend, poor for finding a bug.
2. **Disagreements by kind** (`=diffs`): never reached, untyped, nilability, another class, and for each untyped slot
   the root one step back (which receiver, which gap). It ranked the missing rules, so rules were added in order of
   count instead of by guess. It also lists "over" parameters: typed by the graph and not by the rounds, where a
   wrong type would come from.
3. **Flow trace** (`RUGAROO_TYPEGRAPH_SHOW=<substring>`): every type flowing into matching slots and the method it
   came from. One 3-minute rubocop transpile answers "why does this parameter have this type", where a build takes
   15 minutes.
4. **No-rounds compile against MRI** (`=only`, `scratchpad/graphonly.sh`): the real test, on programs that build in
   seconds to minutes.
5. **A small reproduction.** Each rubocop failure was rebuilt as a ~30-line gem fixture (`gem_lenient/wrapcfg.rb`,
   `ewish.rb`, `consish.rb`), fixed there, and kept as a fixture under both engines.
6. **The slow gate**: rubocop built and checked against MRI on 12 inputs, plus autocorrect. Run once per batch.

## What the failures were

Counting the rubocop builds: eight builds, each failing later than the last.

| kind | examples | lesson |
|---|---|---|
| a flow the graph did not follow | a block given to `Foo.new`, a block on an untyped receiver, `&block` and `block.call`, `send("convert_#{x}")`, assignment to a parameter | anything not walked looks unreached, and unreached reads as "untyped" or, worse, as "no use" |
| a value with no type skipped | an argument whose type was nothing | skip only while solving; once settled it is untyped |
| a join the target cannot express | a union with a `Hash[untyped, untyped]` member: Go's type switch matches no other instantiation | the join has to know what the back end can represent |
| a rule of the old engine not carried over | dynamic calls never type a parameter alone; mixed hash values are untyped; a yielded pair or Array spreads over block parameters | each was one rule, found by a failing program, not by reading the old code |
| a bug the old engine hid | `end_with?(*list)` on an untyped receiver with an empty list raised | better or worse typing moves code onto paths nothing had exercised |

## Closing the typing gap (gate 2)

- **Rank by cost, not by count.** Diffing the untyped-roots report of the two engines by dynamic call sites showed
  one ivar (the Ruby parser lexer's `@herebody_s`) worth 643 sites, more than the whole gap. Counting parameters had
  hidden it: it is one parameter among 13,000.
- **A 20-second comparison loop.** The rounds' parameter types for rubocop are saved once (`RUGAROO_TYPEGRAPH_REF`);
  the graph then solves and compares against them with no rounds and no code generation (`RUGAROO_TYPEGRAPH_STOP`).
  The flow trace now prints the source line of each write, so "why is this local untyped" is one run.
- **Following one root down.** That ivar was untyped because a lexer local was; that local was untyped because of
  lambdas stored in an ivar (no lambda model), pairs unpacked by position (no tuples), and locals assigned an untyped
  value. Each layer was a missing piece of the language, found by the trace, not by reading code.
- **A rule that met the target and was wrong.** Keeping a local typed when an untyped value is assigned to it brought
  rubocop below the rounds' dynamic call count, and broke rubocop: the compiler widens such a local, it does not
  convert at the assignment, so a Proc held where an Array was expected raised. The check against MRI caught it;
  the count alone would have shipped it. A precision rule has to describe what code generation will do, not what
  would be convenient for it to do.

## Observations worth carrying elsewhere

- **Separating "what are the types" from "emit code" is where the speed is.** The same program, the same rules,
  three orders of magnitude apart, because one side builds and discards output to learn a type.
- **Dynamic dispatch cost is by name, not by call.** Cuba has 9 more dynamic call sites under the graph and 72% more
  functions: one new dynamically-called method name keeps every class's method of that name alive. The Go compile
  follows function count.
- **An inference engine can be validated against another one cheaply** when both run in the same process on the
  same program: the old engine was the oracle for the new one's trend, and MRI the oracle for correctness.

## Loops rebuilt (2026-11-28)

A day of rule work was spent waiting: each question about rubocop cost a 3-10 minute transpile, and the one bug class
the fixtures missed cost a 25-minute Go build to see. What changed:

- **Solve and stop** (`RUGAROO_TYPEGRAPH_STOP=1`). The solve is reached about 20 s into a rubocop compile; the rest is
  code generation a typing question does not need. The flow trace, a dump of every slot's type
  (`RUGAROO_TYPEGRAPH_DUMP`) and the check below all run in that window.
- **An invariant instead of a build** (`RUGAROO_TYPEGRAPH_CHECK=1`). After the solve, each gem call's settled argument
  type is compared with the parameter's final type; an argument untyped where the parameter is typed is a run-time
  conversion that can raise. Slots only grow, so a rule that sets a use aside can leave a parameter narrower than a
  call that passed a typed value early and an untyped one later. On the commit that broke rubocop the check lists
  102 such calls, the crashing one among them; after the fix, 0 of 27,947.
- **A watchdog.** A solve past 50 evaluations a method on average stops and names the methods evaluated most. The
  one non-terminating rule of this work (a type nesting deeper each pass) was found by a 24-minute hang.
- **The scripts did the work twice.** The five-program check still compiled each program for two engines after one
  was deleted, and transpiled twice per engine: 2-10 minutes became under 2.
