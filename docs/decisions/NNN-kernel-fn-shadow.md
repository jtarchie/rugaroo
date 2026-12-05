# Decision NNN

**Rule:** A receiverless call of a Kernel function or a top-level def runs the method of self's class when a subclass (or a subclass's metaclass) defines the name, and a user def named like a private Kernel function keeps its own signature.

**Found by** #***: `def self.go = rand(1)` in `K`, with `def self.rand(n) = :sub` in `S < K`, was refused with `Symbol where Integer is expected`, and `format("%d", 1)` ran Kernel's function for `S` too.

1. **The override's signature.** Decision 13 copies the parent's signature onto an unannotated override. Kernel's private functions (and the public module functions `kernelModuleNames` lists, such as `sleep`) are no parent in that sense: a user def of the name in a class or metaclass is typed like any def (decision 146), takes no slot in Kernel's interface (`checkAdaptable` skips it), and an overload twin of Kernel's function (`__Integer_string`) never answers it. Decision 363's `topOverKernel` did this for top-level defs; it now covers class and instance defs of user code. Gem code keeps the old rule.
2. **The call.** In user code, when self's class has a subclass defining the name and the call resolves to one of the prelude's Kernel functions (the private ones and `kernelModuleNames`) or a top-level def, `shadowedSelfCall` emits a type switch on self: one arm per class below the owner whose lookup is not that method (deepest first, so a subclass of `S` still takes `S`'s arm), and after the switch the function called as before. An Object method a subclass overrides (`to_s`, `inspect`, `==`) is left to its existing dispatch, which keeps its static type. The result is `untyped` (the arms' types join to Object). A literal `format` is not inlined there. This extends decision 253's run-time dispatch from explicit receivers in gem code to these receiverless calls in user code; the metaclass chain follows the same rule as the instance one, since `descendantDefines` counts a metaclass's subclasses.
3. **Not covered.** `def self.sleep(*)` still fails (the adapter converts the argument to Float); a block-passing call and gem code keep the old binding.

*See also decisions 13, 146, 253, 363.*
