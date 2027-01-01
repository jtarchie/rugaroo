# Ruby type inference sprint prompts

Three prompts for a multi-agent research sprint. The aim is to find ways to type values that a forward-flow inference leaves untyped in real Ruby gems.

The sprint's score is a prior, not a result. A technique is proven only when it is ported to the type graph and `RUGAROO_UNTYPED_REPORT` on the seven programs moves.

## How to use them

1. Paste prompt 1 into a fresh session on the machine that will run the sprint.
2. Phase 0 builds the harness and stops. Read `CALIBRATION.md` yourself before any lane starts: this is the only human gate.
3. The orchestrator gives prompt 2 to each lane agent, with the lane text filled in, three at a time, in two waves.
4. It gives prompt 3 to one judge agent with a fresh context.

About ten agents in all: harness, three lanes, merge, three lanes, judge, combine.

## What was already measured

Current numbers: `RUGAROO_UNTYPED_REPORT` on the seven gem examples at c25b32b7 (2027-01-01; kramdown, liquid and faraday with `-trace`, as the tests compile them). 6,071 call sites on untyped receivers:

| Program | Sites |
| --- | --- |
| 150_parser | 1,893 |
| 145_sinatra_web | 1,373 |
| 146_sidekiq | 699 |
| 149_faraday | 686 |
| 123_kramdown | 493 |
| 124_liquid | 486 |
| 147_roda_web | 441 |

By the root the report names, which is the first slot the untyped value came from, not the end of the chain:

| Root | Sites | Share |
| --- | --- | --- |
| A parameter | 3,296 | 54% |
| of which a racc `_reduce_N` parameter itself (475 roots) | 858 | 14% |
| of which an untyped argument was passed in (a chain to another root) | 1,315 | 22% |
| of which only dynamic calls reach it | 295 | 5% |
| of which no call reaches it | 233 | 4% |
| of which no reason recorded | 602 | 10% |
| An ivar | 604 | 10% |
| An unannotated return | 484 | 8% |
| A receiver whose type is known but not callable directly (a union, a module, a class object, Object) | 416 | 7% |
| A local | 353 | 6% |
| A missing method | 148 | 2% |
| A core library return | 121 | 2% |
| A gem signature (parameter or return) | 55 | 1% |

An earlier blame analysis, at 6,508 sites and followed to the end of each chain, put 36% at a parameter with no visible caller and 22% of all sites behind racc's one `__send__` line. The 14% above is the `_reduce_N` parameters alone; most of parser's chained parameters (`Builders::Default#value(token)`, `#accessible(node)`) lead back to them, so 22% still fits. Signatures have shrunk since: core returns were about 8% and gem signatures about 3%.

Techniques tried earlier, in the type solver only, at 6,508 sites. Not re-run; Phase 0 uses them to check the harness.

| Technique tried | Calls typed |
| --- | --- |
| Duck typing by the names called on a value (receivers only) | about 9% |
| Typed and untyped copies of each method | 4.4% |
| A method copy per tuple of argument classes (CPA) | 0.2% |
| Solving only reachable methods, or trusting dynamic-call arguments | about 0% |

## Not in the sprint

- The 3% that begins at a signature (core returns 2%, gem signatures 1%) is an audit worklist, not research: `scripts/prelude-untyped-audit` and the gems' `sig/`, done in the repo.
- The 7% whose receiver has a known type that only a dynamic call can call is code generation, not inference: the type is there.
- Context sensitivity as its own lane (Datalog with object- or type-sensitivity, ivars per allocation site). CPA at 0.2% already says callers do not disagree, and Soufflé would not port to a compiler with no new dependencies. Lane H may bring one such idea if it has evidence.

## Stopping points

- Phase 0: calibration passes. If it still fails after two corpus revisions, stop the sprint and prototype in the type graph instead (`RUGAROO_TYPEGRAPH_STOP=1`, about 25 s a loop).
- A lane: it types about 70% of the dev-corpus sites in its blame bucket, or three variants in a row bring no gain, or it has a counterexample it cannot guard.
- The sprint: a technique is worth porting when its judged gain on the held-out corpus projects to at least 5% of the 6,071 sites, with no unguarded unsound answer, and more calls typed per extra method copy than twins (4.4% for 264 functions). Below that it is recorded as failed.
- Inference research as a whole: when what is left begins at a signature (3%), has a type already (7%), or is held untyped on purpose.

Prompt 1 of 3

## Orchestrator

Paste this into the session that runs the sprint.

```
You are orchestrating a research sprint on static type inference for untyped Ruby.
Use the strongest model available for Phase 0, the judge and the combine phase, and
Sonnet subagents for the lanes. Run at most THREE agents at a time. Work in a fresh
directory that is a git repository. Phase 0 installs everything (Ruby 4.0, the prism
gem, racc, the gems named below) and commits a Gemfile.lock; lanes install nothing.

Do not read lane code yourself. Read each lane's LANE.md and result.json only.

## Background
We build an ahead-of-time compiler for closed-world Ruby: all gem source is present,
no eval. Its inference is forward dataflow with one type slot per parameter, local,
ivar and return, joined monotonically to a fixed point. A value it cannot type is
"untyped", and every call on it is a slow dynamic dispatch. Goal: fewer calls on
untyped receivers in real gem code.

The compiler already does the following. The baseline must do them too, and a lane
that rediscovers one has gained nothing:
- a `send`/`public_send`/`method(:x)` whose name is a literal, `define_method` with a
  literal name or a literal list of names, and class macros, become ordinary calls
  and defs.
- a computed `send` whose name a whole-program walk bounds reaches only those names,
  and argument types flow along it. The walk follows literals, interpolations with a
  literal prefix or suffix (`:"on_#{x}"` is every method named `on_*`), a name held
  in a local, ivar, constant, container or Hash default block, aliases, `super` and
  returns. What it cannot follow is "Top": the send reaches every def of any name.
- an ivar, class variable or container a class starts empty (`{}`, `[]`, nil) takes
  the join of everything the program stores in it, through a reader too
  (`tree.children << Element.new`); writes that share no class make a union where one
  holds them, else untyped.
- an ivar read in a module or base class and assigned only by includers or subclasses
  has the type their fields share.
- a rest parameter a method only hands on as `*args` gives the callee each position's
  own type.
- a gem's shipped signature is used, and ignored for a member its code contradicts.
The open cases are a name the walk leaves Top, a class held as data, and a value
whose class depends on its position or on a tag.

## Already measured. Do not re-propose these without new evidence.
Programs: liquid, kramdown, faraday, sidekiq, sinatra, roda, the parser gem.
6,071 call sites on untyped receivers in total today; the technique numbers below
were measured when it was 6,508.
- At run time ~93% of dynamic call sites see exactly ONE receiver class. The programs
  are monomorphic; the analysis cannot see it.
- Cartesian Product Algorithm (a method copy per argument-class tuple): fully types
  0.2% of the calls. Callers do not disagree; they pass already-untyped values.
- Typed/untyped method twins: 4.4%, for 264 extra functions.
- Duck typing (candidates = classes answering the called names): ~9% of receivers,
  but results stay untyped. 67% of calls use a name String/Array/Hash also answers,
  and one class with method_missing answers every name.
- Reachability-first solving, and trusting arguments of dynamic calls: ~0%.
- Hindley-Milner and structural/interface types do not fit: subtyping, nil, and a
  target language that needs nominal classes.
- Context sensitivity in general (per allocation site, per call string) is expected
  to be null for the same reason CPA is.

## Where untyped BEGINS (share of the 6,071 sites, by the first slot it came from)
- 54%: a parameter.
  - 14% of ALL sites are the parameters of racc's 476 `_reduce_N(val, _values,
    result)` grammar actions in the parser gem, run by one line:
    `__send__(method_id, tmp_v, vstack, tmp_v[0])`. `val` is a slice of racc's value
    stack, mixing tokens and AST nodes. Followed down the chain (a reduce action
    passes `val[0]` to a builder method, whose parameter is then untyped too) an
    earlier analysis put this one line behind about 22% of all sites.
  - 22%: the caller passed a value that was already untyped (a chain).
  - 5%: only calls on untyped receivers reach it.
  - 4%: no call reaches it. The method IS called, through routes the solver does not
    follow: a `send` whose name the walk leaves Top, `initialize` reached by
    `klass.new(...)` where klass comes from a Hash or variable, callbacks, a block
    made into a method.
- 10%: an ivar (set by another class, or holding values of several classes).
- 8%: an unannotated return (it returns one of the above).
- 7%: the receiver's type is known but is a union, a module, a class object or
  Object. (Out of scope: code generation.)
- 6%: a local.
- 2%: a method no class defines.
- 2%: a core library method whose signature returns untyped. (Out of scope: an audit.)
- 1%: a gem's own signature says untyped. (Out of scope: an audit.)
Heterogeneous containers (options hashes, AST children, racc's stack) sit under the
ivar, local and return rows.

## Phase 0: shared harness (ONE agent, finish before Phase 1)
1. corpus/dev/ and corpus/held/: 30-50 Ruby files of 30-150 lines in all, about two
   thirds in dev and one third in held, each pattern present in both. Each file is
   DISTILLED from real code in the gems above, keeping the real shape: class
   registries, visitor dispatch by computed name, options hashes, tag-typed AST
   nodes, middleware stacks, and at least five small racc grammars with their
   generated parsers. Every file names the gem file it came from in its first line,
   runs under plain `ruby` and exercises its own code. No invented toy programs.
2. oracle.rb: run each file under TracePoint; record per call site the receiver
   classes and argument classes seen, and how many times it ran. Key a site by
   file:line:name; where two calls of one name share a line, split the line in the
   corpus file.
3. baseline.rb: a small forward-flow inferencer over Prism's AST that matches the
   Background paragraph, with return types for the core methods the corpus calls.
   Per call site it prints the inferred receiver class set or "untyped", and for an
   untyped receiver the origin from the blame list. Implement the "already does" list
   only as far as the corpus exercises it, and list in README.md what is left out.
   Aim for under 1,500 lines so lanes can fork it.
4. score.rb: per technique, over every call site the oracle saw:
   - typed: the inferred set is a single class, or a single class and nil
   - sound: the inferred set contains every class the oracle saw. An unsound answer
     counts against the technique unless it emits a guard with a fallback path.
   - cost: extra method copies needed
   Prints baseline vs technique by site AND weighted by how often each site ran,
   overall, per corpus file, and per source gem. It also writes result.json with the
   same numbers. A full run takes under 60 seconds.
5. Calibrate, and write CALIBRATION.md:
   - the baseline's shares on the corpus beside the list above. Parameter, ivar,
     return and local must each be within 10 points of its share, and racc's reduce
     parameters must be between 10% and 30%.
   - CPA and duck typing implemented on the baseline, as throwaway checks. CPA must
     type under 3% of untyped-receiver calls and duck typing under 15%. If either
     scores high, the harness is easier than the real programs: fix the corpus.
   If calibration still fails after two corpus revisions, STOP and report that; do
   not start Phase 1.
6. Move corpus/held/ to a sibling directory outside this repository BEFORE the first
   commit, so no branch or history holds it. Tell only the orchestrator its path.
   Then commit and tag `harness-v1`.

STOP after Phase 0 and show CALIBRATION.md to the user. Continue when they say so.

## Phase 1: lanes (each in its own git worktree and branch, from harness-v1)
Give each agent the LANE BRIEF with its lane text filled in. Never tell a lane that a
held-out corpus exists on disk or where it is.

Wave 1, in parallel:
A. Hidden call edges the name walk leaves Top: a name that comes from a parameter of
   a method a core or runtime method calls, from `method(x)`/`instance_method`, from
   a container the walk cannot follow, from a String edited in place, or from
   parsed input. Also callbacks: a block or Proc stored and called later, and a
   method the runtime calls (`method_missing`, `respond_to_missing?`, `each` for
   Enumerable, `call`, `to_proc`, hooks). Resolve each to concrete targets AND flow
   argument types along it.
B. Class values as data: track which class objects flow through constants, hashes,
   arrays and variables, so `registry[name].new(...)` types initialize's parameters.
C. racc value stacks: derive the type of each `val[i]` in a reduce action from the
   grammar. What each action returns is the type of its nonterminal; that feeds every
   rule that consumes it. Work from the generated parser's tables, which is what a
   closed-world compiler is given; use the .y file only if the published gem ships it,
   and say which you used.

After wave 1, ONE agent merges the lanes whose gain is sound on the dev corpus into
one baseline, reruns the score and tags it `harness-v2`. Start wave 2 from it, so each wave-2 lane reports
what it adds once those origins are gone.

Wave 2, in parallel:
D. Heterogeneous containers: per-key record types, per-index tuples, and types that
   depend on a tag field (`node.type == :send` implies the shape of `node.children`).
F. Guarded speculation: use the names called on a value, or the classes the
   whole-program analysis says can reach it, to pick a class and emit "if it is C,
   typed path, else dynamic path". Report hit rate and code-size cost. Never treat a
   guess as a type. A run-time profile may NOT choose the class; report what a
   profile would have chosen only as the ceiling.
H. Wildcard: survey TypeProf, Sorbet, pytype and Pyright inference, TAJS, Doop, and
   Self/V8 type feedback. Bring ONE idea not in lanes A-F with a prototype and score.

## Phase 2: judge (ONE agent, fresh context)
Give it the JUDGE BRIEF and the path of the held-out corpus.

## Phase 3: combine (ONE agent)
Merge every lane the judge ruled "holds" or "holds with a guard" into one inferencer
and score it on dev and held. Lanes A, B and C share one origin, so their gains do
not add: report the combined number and each lane's share of it when removed.

## Deliver: REPORT.md
Build the tables from the result.json files, not from the lanes' prose.
1. Table: technique, typed calls gained over baseline on held (by site and weighted),
   unsound answers, extra copies, which origin from the blame list it removes, and
   the projected share of all sites (origin's share of the 6,071 sites x the fraction of
   that origin's corpus sites it typed).
2. A verdict per technique: worth porting only if the projection is at least 5%, it
   has no unguarded unsound answer, and it types more calls per extra copy than
   twins did (4.4% for 264 functions). Otherwise failed.
3. For the top 3: the rule in one paragraph, its soundness argument, the smallest
   corpus file showing it, and what would block it in a real compiler.
4. Ideas that failed, each with the number that killed it.
5. The combined score from Phase 3.
Report a lane that failed as failed. Do not average it away or leave it out.
```

Prompt 2 of 3

## Lane brief

One per research lane. Replace \<LANE TEXT> with the lane's paragraph from prompt 1.

```
You are one lane of a research sprint on static type inference for untyped Ruby.
Read README.md and CALIBRATION.md in this directory first: they explain the corpus,
the oracle, the baseline inferencer and score.rb. You are on your own git branch.
Install nothing.

Your lane: <LANE TEXT>

Rules:
- Add your technique to baseline.rb. Keep the baseline's other rules unchanged so the
  score difference is yours alone; the judge will diff your branch against the tag.
- A claim counts only with a score.rb run on the WHOLE dev corpus, plus the per-file
  breakdown showing which files it helped and which it made worse. Commit the
  result.json of your best run.
- Write a soundness argument in three sentences: what must be true of the program,
  and what happens at run time when it is not. The program must raise what Ruby
  raises, or fall back to the dynamic path.
- Closed-world, whole-program assumptions are allowed. eval, run-time reflection, a
  by-name method table, and a type chosen from a run-time profile are not.
- Prefer removing the ORIGIN of an untyped value over coping with it downstream.
- If the corpus lacks the pattern you need, add a distilled file from the real gem
  under corpus/extra/<your lane>/, naming the gem file it came from, and rerun the
  oracle. Report the score with and without your added files. Do not write a toy to
  fit your technique, and do not edit corpus/dev/.
- Stop when you type about 70% of the untyped sites your lane's origin accounts for,
  or after three variants in a row with no gain, or when you find a wrong answer you
  cannot guard. Say which.

Write LANE.md: the rule, the score before and after, the soundness argument, the
best and worst corpus file for it, what you tried that failed and the number that
killed it, and what would make this hard in a real compiler.
```

Prompt 3 of 3

## Judge brief

For one agent with a fresh context, after the lanes finish.

```
You are the judge of a research sprint on static type inference for untyped Ruby.
You have not seen the lanes' reasoning. The held-out corpus is at <HELD PATH>, called
corpus/held below; no lane was told of it. Read README.md and CALIBRATION.md, then each lane's LANE.md and
code on its branch.

For every lane:
1. Rerun its score on corpus/dev from its branch alone. Record whether the claimed
   numbers reproduce.
2. Score it on corpus/held, which the lane never saw. This is the number that counts.
3. Attack its soundness argument: write the smallest Ruby program where the technique
   gives a wrong type with no guard. If you find one, add it to corpus/held/, rerun
   the oracle and the score, and record the new numbers.
4. `git diff` its baseline.rb against the tag it started from (harness-v1 or
   harness-v2). Record any change to a rule outside its lane.
5. Report its gain with its own corpus/extra/ files left out. A gain confined to
   files its own agent added does not count.

Write JUDGE.md and judge.json: per lane, reproduced yes/no, dev score, held score,
counterexamples found, score after counterexamples, and a verdict of "holds", "holds
with a guard" or "does not hold". Then rank the lanes by gain on held that survived.
Do not soften a failed verdict.
```
