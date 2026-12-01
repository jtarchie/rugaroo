# Decision NNN

**Rule:** A user subclass of Numeric includes a hidden prelude module, `NumericDefaults`, in place of Comparable: MRI's Numeric defaults (abs, magnitude, negative?, positive?, zero?, nonzero?, to_int, integer?, real?, floor, ceil, round, truncate) and untyped comparison operators, each defined over the class's own `<=>`, `<`, `-@`, `to_i` and `to_f` as MRI's numeric.c calls them.

Amends 365 (its loose end "Numeric's defaults are absent"); see also 142, 139. #178.

`superclassOf` includes `NumericDefaults` (prelude/numeric.rb, `@hidden`, so `ancestors` leaves it out) instead of Comparable. The class's own methods win, then the defaults. Comparable's `<`, `<=`, `>`, `>=`, `==`, `between?` and `clamp` take `(self)`, and the `Comparable_Self` constraint every Comparable includer must meet requires `<=>(Self)`; a Numeric's operators take the Integer 0 (`negative?` is `self < 0`), so the Comparable include made `m.abs` untypeable. The module therefore carries its own comparison operators with untyped operands, built on the includer's `<=>`, which it calls dynamically (`__cmp`). The defaults' bodies call the includer's `<`, `>` and `-@` dynamically, so `abs` and `magnitude` answer `untyped`. `zero?` is `self == 0`, as MRI's `num_zero_p`, so a class's own `==` wins over the module's. The closed Numeric set of decision 142 is unchanged.

Still loose ends: `is_a?(Numeric)`/`is_a?(Comparable)`/`ancestors`, coerce arithmetic, Math functions. A user `<=>` that no call types has an untyped parameter and warns (decision 183).

**Proof:** `number_test.rb` `NumericSubclassTest#test_numeric_defaults`; `testdata/run/numeric_subclass_defaults.rb` (the issue's repro).
