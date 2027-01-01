# prelude/module.rb
# rbs_inline: enabled

#
# Class objects. Every class and module has one: an instance of its
# metaclass, which the transpiler generates and which inherits from Class
# (or Module, for modules). Each metaclass also gets a generated constant
# table, in definition order; MRI orders `constants` by its symbol table,
# so programs should not depend on the order.

class Module < Object
  # Overridden by every class object's generated name.
  #: () -> String
  def name = ""

  # Whether this is a singleton class: rugaroo has no singleton class objects
  # (`singleton_class` is not supported), so never. Revisit if it ever is.
  #: () -> bool
  def singleton_class? = false

  #: () -> String
  def to_s = name

  #: () -> String
  def inspect = name

  # Case equality: obj is an instance of this class (or includes this
  # module). The class object's descriptor answers (decisions 76, 506).
  #: (untyped) -> bool
  def ===(obj) = %x{ Boolean(rbIsInstanceOf(self, obj)) }

  #: (?bool) -> Array[Symbol]
  def constants(inherit = true) = %x{
    out := &Array[Symbol]{}
    for _, c := range any(self).(rbConstTable)._Consts("") {
      if p, ok := c.value.(rbEvalConst); ok && !*p.defined {
        continue
      }
      if bool(inherit) || !c.inherited {
        out.s = append(out.s, Symbol(c.name))
      }
    }
    return out
  }

  # Public instance methods from a generated table, without Object's and
  # Kernel's (decision 77). instance_methods and method_defined? also read the
  # protected table (decision 331).
  #: (?bool) -> Array[Symbol]
  def public_instance_methods(inherit = true) = %x{
    return rbMethodNames(rbDescOf(self).descMethods, bool(inherit))
  }

  #: (?bool) -> Array[Symbol]
  def instance_methods(inherit = true) = public_instance_methods(inherit) + protected_instance_methods(inherit)

  # `define_method(name, &block)`, `instance_method(name)` and `remove_method(name)` in a row (decision 603): the method
  # that runs block on what it is bound to, never on the class.
  #: (String | Symbol) { (*untyped) [self: untyped] -> untyped } -> UnboundMethod[untyped]
  def __rugaroo_unbound_block(name, &block) = %x{ return rbUnboundBlock(any(self).(ModuleI), name, blk) }

  # Protected instance methods, from their own generated table (decision 331).
  #: (?bool) -> Array[Symbol]
  def protected_instance_methods(inherit = true) = %x{
    return rbMethodNames(rbDescOf(self).descProtectedMethods, bool(inherit))
  }

  # Private instance methods from a generated table (decision 181).
  #: (?bool) -> Array[Symbol]
  def private_instance_methods(inherit = true) = %x{
    return rbMethodNames(rbDescOf(self).descPrivateMethods, bool(inherit))
  }

  # Its own singleton methods (Kernel's module functions too), from a generated table (decision 181).
  # ponytail: an extended module's methods are left out.
  #: (?bool) -> Array[Symbol]
  def singleton_methods(all = true) = %x{
    d := rbDescOf(self)
    out := rbMethodNames(d.descSingletonMethods, true)
    for d = rbDescOf(d.descSuperclass); bool(all) && d != nil && !d.descAll; d = rbDescOf(d.descSuperclass) {
      for _, k := range d.descSingletonMethods {
        if !slices.Contains(out.s, Symbol(k.name)) {
          out.s = append(out.s, Symbol(k.name))
        }
      }
    }
    return out
  }

  # public_methods(false) is the singleton methods; with true MRI adds Module's and Object's, which this leaves out (ponytail).
  #: (?bool) -> Array[Symbol]
  def public_methods(all = true) = singleton_methods(all)

  #: (untyped, ?bool) -> bool
  def private_method_defined?(name, inherit = true) = private_instance_methods(inherit).include?(__method_sym(name))

  # A method name argument: a Symbol or String, else MRI's TypeError.
  #: (untyped) -> Symbol
  def __method_sym(name)
    return name if name.is_a?(Symbol)
    return name.to_sym if name.is_a?(String)

    raise TypeError, "#{name.inspect} is not a symbol nor a string"
  end

  # Itself, its modules and its superclasses' (with Object, Kernel and BasicObject), from a generated table.
  #: () -> Array[Module]
  def ancestors = %x{
    out := &Array[ModuleI]{}
    all, _ := rbAncestorsOf(self)
    for _, k := range all {
      out.s = append(out.s, k.(ModuleI))
    }
    return out
  }

  # -1 when other is an ancestor, 1 when a descendant, 0 for itself, nil for an unrelated module or anything else.
  #: (untyped) -> Integer?
  def <=>(other) = %x{ rbModuleSpaceship(self, other) }

  #: () -> Array[Module]
  def included_modules = %x{
    out := &Array[ModuleI]{}
    all, _ := rbAncestorsOf(self)
    for _, k := range all {
      if rbIsModuleObj(k) {
        out.s = append(out.s, k.(ModuleI))
      }
    }
    return out
  }

  # Run-time include (liquid's `send(:include, filter)`) takes only a latent include the traced run saw (decision 331); typed Module, not self, as a `-> self` body costs every class object a forwarder and a wrapper (decision 506).

  #: (*untyped) -> Module
  def include(*mods)
    mods.each { |m| __include_at_run(m) }
    self
  end

  #: (untyped) -> void
  def __include_at_run(mod) = %x{ rbIncludeAtRun(self, mod) }

  # Run-time visibility of methods a computed module got as it loaded (Sequel's `mod.send(:private, name)`): the method has
  # the visibility boot saw it end with, so this checks that it is private already and answers its arguments.
  #: (*untyped) -> untyped
  def private(*names)
    names.flatten.each { |n| __private_at_run(__method_sym(n)) }
    names.size > 1 ? names : names.first
  end

  #: (Symbol) -> void
  def __private_at_run(name) = %x{
    if slices.Contains(rbMethodNames(rbDescOf(self).descMethods, true).s, name) {
      panic(NewNotImplementedError(Ref(String("rugaroo: " + string(any(self).(ModuleI).Name()) + "#" + string(name) + " is made private at run time, where the traced run left it public (decision 612)"))))
    }
  }

  # Run-time extend of a module held in a variable (Sequel's `extend(class_methods)`): the closed world gave the class
  # every module boot saw it extend, so this checks that it did (decisions 241, 612).
  #: (*untyped) -> Module
  def extend(*mods)
    mods.each { |m| __extend_at_run(m) }
    self
  end

  #: (untyped) -> void
  def __extend_at_run(mod) = %x{ rbExtendAtRun(self, mod) }

  # Whether mod is among the modules self includes, its ancestors' too (Homebrew's `cmd_class&.include?(ShellCommand)`).
  #: (untyped) -> bool
  def include?(mod) = %x{
    if !rbIsModuleObj(mod) {
      panic(NewTypeError(Ref(String("wrong argument type " + rbClassName(mod) + " (expected Module)"))))
    }
    all, _ := rbAncestorsOf(self)
    for _, k := range all {
      if k == mod {
        return true
      }
    }
    return false
  }

  #: (untyped, ?bool) -> bool
  def public_method_defined?(name, inherit = true) = public_instance_methods(inherit).include?(__method_sym(name))

  #: (untyped, ?bool) -> bool
  def method_defined?(name, inherit = true)
    sym = __method_sym(name)
    public_instance_methods(inherit).include?(sym) || protected_instance_methods(inherit).include?(sym)
  end

  #: (untyped, ?bool) -> bool
  def protected_method_defined?(name, inherit = true) = protected_instance_methods(inherit).include?(__method_sym(name))

  # Every constant of the closed world is defined already: none waits on an autoload (decision 324).
  #: (untyped, ?bool) -> String?
  def autoload?(name, inherit = true) = nil

  # An autoload with run-time arguments (rubocop's `register_cop` calls `autoload constant_name, path`): the files the
  # program loads are compiled in already, so there is nothing to register (decisions 324, 444).
  #: (untyped, untyped) -> nil
  def autoload(name, path) = nil

  # The transpiler narrows the result type: a literal name gets that
  # constant's type, any other name the join of the module's constants.
  #: (untyped, ?bool) -> untyped
  def const_get(name, inherit = true) = %x{
    val, missing := rbConstResolve(self, name, bool(inherit))
    if missing != "" {
      panic(NewNameError(Ref(String(missing))))
    }
    return val
  }

  #: (untyped, ?bool) -> bool
  def const_defined?(name, inherit = true) = %x{
    _, missing := rbConstLookup(self, name, bool(inherit), false)
    return Boolean(missing == "")
  }

  # The value, as MRI's const_set returns (decision 231). ponytail: the constant table is fixed at compile time, so
  # const_get/constants do not see a name set here; boot (decision 161) could declare what load-time const_sets make.
  #: [T] (untyped, T) -> T
  def const_set(name, value)
    n = __method_sym(name).to_s
    raise NameError, "wrong constant name #{n}" unless n.match?(/\A[A-Z]\w*\z/)

    value
  end

  # The name and value of an evaluated `def x() :y; end`, or the method `def x?() !!x; end` negates twice (true last):
  # what a gem's class method that defines class methods by name evaluates for a plain value (decision 605).
  #: (untyped) -> [String, untyped, bool]
  def __rugaroo_literal_def(src)
    m = src.to_s.match(/\Adef ([^\s(]+)\(\) (.*); end\z/m)
    name = m ? m[1].to_s : ""
    text = m ? m[2].to_s : ""
    case text
    when "true" then return [name, true, false]
    when "false" then return [name, false, false]
    when "nil" then return [name, nil, false]
    when /\A-?\d+\z/ then return [name, text.to_i, false]
    when /\A:\w+[?!=]?\z/ then return [name, text[1..].to_s.to_sym, false]
    when /\A:"[^"\\#]*"\z/ then return [name, text[2...-1].to_s.to_sym, false]
    when /\A!!\w+\z/ then return [name, text[2..], true]
    end
    raise NotImplementedError, "rugaroo: class_eval of a String at run time is not supported: #{src}"
  end
end

class Class < Module
  # The parent's class object; nil above Object, whose BasicObject has none in rugaroo.
  #: () -> Class?
  def superclass = %x{
    k, ok := rbDescOf(self).descSuperclass.(ClassI)
    if !ok {
      return nil
    }
    return &k
  }

  #: () -> Array[Class]
  def subclasses = %x{
    out := &Array[ClassI]{}
    for _, k := range rbDescOf(self).descSubclasses {
      out.s = append(out.s, k.(ClassI))
    }
    return out
  }
end
