# Decision 552

**Rule:** A class or module statement on a constant that names a class reopens that class; when only inference knows the class, an empty body is accepted and checked to be a class, and a body with definitions is a compile error.

`A = Integer; class A; def twice = self * 2; end` reopens Integer, as in MRI
(decision 203: a constant holding a class names that same class object). The
`A is already a constant` error stays for values that can never be a class
(`Thing = 1`).

A constant whose value is a call (`A = id(1).class`) is typed only after link
and inference, but class bodies attach at collect time. So such a statement
with an empty body declares nothing, and once the constant is typed it must be
a class (a module for `module A`): otherwise `A is not a class`, as MRI's
TypeError. A constant typed only as `Class`, `Module` or untyped
(`[1, "a"].sample.class`) names a class only the run knows, and a body with
definitions or a superclass (`class A < String`, whose mismatch check needs the
class) is a compile error as well; each says to reopen the class by name or
assign a class constant. `class A` where A names a module (or
the reverse) keeps the "already defined as" error; decision 142's
`class Numeric` exception is unchanged.
