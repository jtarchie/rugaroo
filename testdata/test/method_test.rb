# rbs_inline: enabled

require "minitest/autorun"

#: (Integer) -> Integer
def method_twice(n) = n * 2

#: (Integer, Integer) -> Integer
def method_add(a, b) = a + b

#: (Integer, Integer) -> Integer
def method_sub(a, b) = a - b

#: (Integer) -> Integer
def method_neg(a) = -a

#: (Integer, ?Integer) -> Integer
def method_opt(a, b = 10) = a + b

#: (String, *String) -> String
def method_join(head, *rest) = ([head] + rest).join("-")

#: (Integer, ?k: Integer) -> Integer
def method_kw(a, k: 1) = a * k

#: () -> Integer
def method_seven = 7

#: (String) -> void
def method_log(s)
  MethodTests::LOG << s
end

module MethodTests
  LOG = [] #: Array[String]

  class Animal
    #: () -> String
    def speak = "..."

    #: (String) -> String
    def greet(who) = "#{speak} #{who}"

    #: (Integer) -> Integer
    def self.build(x) = x + 1
  end

  class Dog < Animal
    #: () -> String
    def speak = "woof"
  end

  class Counter
    attr_reader :total #: Integer

    #: () -> void
    def initialize
      @total = 0
    end

    #: (Integer) -> void
    def add(n)
      @total += n
    end

    #: (Array[Integer]) -> void
    def add_all(xs)
      xs.each(&method(:add))
    end

    #: () -> Method
    def adder = method(:add)
  end

  class Shape
    #: (String, ?String) -> String
    def label(s, suffix = "") = "shape " + s + suffix

    #: (Integer, ?k: Integer) -> Integer
    def scale(n, k: 2) = n * k
  end

  class Square < Shape
    #: (String, ?String) -> String
    def label(s, suffix = "") = "square " + s + suffix
  end

  class MethodTest < Minitest::Test
    # A generic method has no Method object here, but its parameters are known (decision 599).
    class Generic
      #: [T] (T, ?size: Integer) -> T
      def self.pick(x, size: 1) = x
    end

    def test_generic_parameters
      assert_equal [[:req, :x], [:key, :size]], Generic.method(:pick).parameters
    end

    def test_several_double_splats
      a = { print_stdout: false } #: Hash[Symbol, untyped]
      b = { timeout: 3, x: 1 } #: Hash[Symbol, untyped]
      c = { x: 2 } #: Hash[Symbol, untyped]
      assert_equal ["[\"u\"] false 3 {x: 2}", "[\"v\"] false nil {verbose: true, x: 2}"], [method_curl("u", **a, **b, **c), method_curl("v", **a, verbose: true, **c)]
    end

    def test_block_argument
      assert_equal [2, 4], [1, 2].map(&method(:method_twice))
      assert_equal [4, 5], [1, 2].map(&3.method(:+))
      assert_equal 6, [[1, 2], [3]].sum { |xs| xs.sum(&method(:method_neg)) } * -1
      assert_equal [11, 12], [1, 2].map(&method(:method_opt))
      d = Dog.new
      assert_equal ["woof a", "woof b"], ["a", "b"].map(&d.method(:greet))
    end

    def test_block_argument_iterator
      ["x", "y"].each(&method(:method_log))
      assert_equal ["x", "y"], LOG.last(2)
      c = Counter.new
      c.add_all([1, 2, 3])
      assert_equal 6, c.total
    end

    def test_call_forms
      m = method(:method_twice)
      assert_equal 10, m.call(5)
      assert_equal 8, m.(4)
      assert_equal 6, m[3]
      assert_equal 4, m === 2
      assert_equal 7, method(:method_seven).call
      assert_equal 3, method(:method_add).call(1, 2)
    end

    def test_optional_and_rest
      assert_equal 11, method(:method_opt).call(1)
      assert_equal 3, method(:method_opt).call(1, 2)
      assert_equal "a", method(:method_join).call("a")
      assert_equal "a-b-c", method(:method_join).call("a", "b", "c")
      assert_equal 5, method(:method_kw).call(5)
    end

    def test_reflection
      m = method(:method_twice)
      assert_equal 1, m.arity
      assert_equal [[:req, :n]], m.parameters
      assert_equal :method_twice, m.name
      assert_equal Object, m.owner
      assert m.receiver.equal?(self)
      assert_equal(-2, method(:method_opt).arity)
      assert_equal [[:req, :a], [:opt, :b]], method(:method_opt).parameters
      assert_equal(-2, method(:method_join).arity)
      assert_equal [[:req, :head], [:rest, :rest]], method(:method_join).parameters
      assert_equal(-2, method(:method_kw).arity)
      assert_equal [[:req, :a], [:key, :k]], method(:method_kw).parameters
      assert_equal 0, method(:method_seven).arity
      assert_equal [], method(:method_seven).parameters
    end

    def test_core_methods
      plus = 1.method(:+)
      assert_equal 1, plus.arity
      assert_equal [[:req]], plus.parameters
      assert_equal Integer, plus.owner
      assert_equal 1, plus.receiver
      assert_equal "#<Method: Integer#+(_)>", plus.inspect
      center = "x".method(:center)
      assert_equal(-1, center.arity)
      assert_equal [[:rest]], center.parameters
      assert_equal "#<Method: String#center(*)>", center.inspect
      assert_equal "#<UnboundMethod: String#length()>", String.instance_method(:length).inspect
      # a core method MRI writes in Ruby names its parameters: prism's unpack1 polyfill looks for offset (decision 427)
      assert_equal [[:req, :fmt], [:key, :offset]], String.instance_method(:unpack1).parameters
      assert_equal [[:key, :freeze]], Object.instance_method(:clone).parameters
      assert_equal(-1, Object.instance_method(:clone).arity)
      assert_equal "  x  ", center.call(5)
      assert_equal "**x**", center.call(5, "*")
    end

    def test_inspect
      file = __FILE__
      m = method(:method_twice)
      assert_equal "#<Method: MethodTests::MethodTest(Object)#method_twice(n) F:6>", m.inspect.sub(file, "F")
      assert_equal m.inspect, m.to_s
      assert_equal "#<Method: MethodTests::Dog(MethodTests::Animal)#greet(who) F:42>", Dog.new.method(:greet).inspect.sub(file, "F")
      assert_equal "#<Method: MethodTests::Dog#speak() F:50>", Dog.new.method(:speak).inspect.sub(file, "F")
      assert_equal "#<Method: MethodTests::Animal.build(x) F:45>", Animal.method(:build).inspect.sub(file, "F")
      assert_equal "#<UnboundMethod: Object#method_twice(n) F:6>", m.unbind.inspect.sub(file, "F")
      assert_equal "#<Method: MethodTests::MethodTest(Object)#method_opt(a, b=...) F:18>", method(:method_opt).inspect.sub(file, "F")
      assert_equal "#<Method: MethodTests::MethodTest(Object)#method_kw(a, k: ...) F:24>", method(:method_kw).inspect.sub(file, "F")
      assert_equal "#<Method: MethodTests::Counter#total() F:54>", Counter.new.method(:total).inspect.sub(file, "F")
    end

    def test_singleton
      b = Animal.method(:build)
      assert_equal 3, b.call(2)
      assert_equal "#<Class:MethodTests::Animal>", b.owner.inspect
      assert_equal :build, b.name
    end

    def test_to_proc_and_curry
      pr = method(:method_add).to_proc
      assert_equal 5, pr.call(2, 3)
      assert pr.lambda?
      assert_equal 2, pr.arity
      assert_equal 6, method(:method_twice).to_proc.(3)
      assert_equal 3, method(:method_add).curry[1][2]
      assert_equal 6, method(:method_twice).curry[3]
      inc = method(:method_add).curry(2)[1]
      assert_equal [2, 3], [1, 2].map(&inc)
    end

    def test_equality
      m = method(:method_twice)
      assert m == method(:method_twice)
      assert m.eql?(method(:method_twice))
      assert m.hash == method(:method_twice).hash
      refute m == method(:method_neg)
      refute 1.method(:+) == 2.method(:+)
      assert 1.method(:+) == 1.method(:+)
      assert String.instance_method(:upcase) == String.instance_method(:upcase)
      refute String.instance_method(:upcase) == String.instance_method(:downcase)
    end

    def test_unbound
      um = String.instance_method(:upcase)
      assert_equal "ABC", um.bind("abc").call
      assert_equal "XY", um.bind_call("xy")
      assert_equal :upcase, um.name
      assert_equal String, um.owner
      len = String.instance_method(:length)
      assert_equal 0, len.arity
      assert_equal [], len.parameters
      assert_equal 3, len.bind_call("abc")
      g = Animal.instance_method(:greet)
      assert_equal 1, g.arity
      assert_equal [[:req, :who]], g.parameters
      assert_equal "woof you", g.bind_call(Dog.new, "you")
      # MRI binds this definition, not the subclass's override
      assert_equal "...", Animal.instance_method(:speak).bind_call(Dog.new)
      assert_equal "woof", Dog.instance_method(:speak).bind(Dog.new).call
      assert_equal :center, "x".method(:center).unbind.name
      assert_equal 1, method(:method_twice).unbind.arity
    end

    def test_override_found_at_run_time
      a = Dog.new #: Animal
      m = a.method(:speak)
      assert_equal "woof", m.call
      assert_equal Dog, m.owner
      assert_equal "#<Method: MethodTests::Dog#speak() F:50>", m.inspect.sub(__FILE__, "F")
      g = a.method(:greet)
      assert_equal Animal, g.owner
    end

    def test_unbind_rebind
      um = Dog.new.method(:speak).unbind
      assert_equal MethodTests::Dog, um.owner
      d = Dog.new
      m = um.bind(d)
      assert m.receiver.equal?(d)
      assert_equal "woof", m.call
      begin
        um.bind(Animal.new)
        flunk "bind to a superclass instance"
      rescue TypeError => e
        assert_equal "bind argument must be an instance of MethodTests::Dog", e.message
      end
    end

    def test_dispatch_tables
      ops = { add: method(:method_add), sub: method(:method_sub) }
      assert_equal 5, ops[:add]&.call(2, 3)
      assert_equal [3, -1], ops.values.map { |m| m.call(1, 2) }
      list = [method(:method_twice), method(:method_neg)]
      assert_equal [6, -3], list.map { |m| m.call(3) }
      mixed = { twice: method(:method_twice), add: method(:method_add) } #: Hash[Symbol, Method]
      assert_equal 8, mixed.fetch(:twice).call(4)
      assert_equal 9, mixed.fetch(:add).call(4, 5)
      assert_equal [1, 2], mixed.values.map(&:arity)
      table = {} #: Hash[Symbol, Method]
      table[:seven] = method(:method_seven)
      assert_equal 7, table.fetch(:seven).call
    end

    def test_case_when
      even = 2.method(:==)
      got = case 2
            when even then "two"
            else "other"
            end
      assert_equal "two", got
    end

    def test_inside_a_class
      c = Counter.new
      m = c.adder
      m.call(4)
      m.(5)
      assert_equal 9, c.total
      assert m.receiver.equal?(c)
      assert_equal Counter, m.owner
    end

    def test_void_and_kernel
      log = method(:method_log)
      log.call("z")
      assert_equal "z", LOG.last
      pm = method(:puts)
      assert_equal Kernel, pm.owner
      assert_equal(-1, pm.arity)
      assert_equal [[:rest]], pm.parameters
      assert_equal :size, [1, 2].public_method(:size).name
      assert_equal 2, [1, 2].public_method(:size).call
    end

    def test_untyped_kernel_function
      o = Object.new
      assert_equal "1", o.method(:format).call("%d", 1)
      assert_equal 12, o.method(:Integer).call("12")
      assert_equal "3", 5.method(:format).call("%d", 3)
      assert_equal "2", ImA.new.method(:format).call("%d", 2)
      assert_equal "ff", method(:sprintf).call("%x", 255)
      raised = begin
        o.public_method(:format)
        nil
      rescue NameError => e
        e
      end
      assert_kind_of NameError, raised
    end

    def test_untyped_receiver
      x = 5 #: untyped
      m = x.method(:+)
      assert_equal 7, m.call(2)
      assert_equal :+, m.name
      assert_equal 5, m.receiver
    end

    def test_optional_args_bind_the_definition
      # through dyn too: MRI binds Shape's label, not Square's override
      assert_equal "shape a!", Shape.instance_method(:label).bind_call(Square.new, "a", "!")
      assert_equal "shape a!", Shape.instance_method(:label).bind(Square.new).call("a", "!")
    end

    def test_struct_target_with_keywords
      assert_equal 6, Shape.new.method(:scale).call(3)
      assert_equal 8, Shape.instance_method(:scale).bind_call(Square.new, 4)
    end

    def test_hash_key_survives_receiver_mutation
      a = [1] #: Array[Integer]
      h = { a.method(:size) => 1 } #: Hash[Method[^() -> Integer], Integer]
      a << 2
      assert_equal 1, h[a.method(:size)]
    end

    def test_class
      assert_equal Method, method(:method_twice).class
      assert_equal UnboundMethod, String.instance_method(:upcase).class
      assert_kind_of Method, method(:method_twice)
    end

    def test_instance_method_on_run_time_class
      assert_equal [ImBase, ImB, ImB], [ImA.new.brew_owner, ImB.new.brew_owner, ImC.new.brew_owner]
      assert_equal [1, 2, 2], [ImA.new.brew_bound, ImB.new.brew_bound, ImC.new.brew_bound]
    end
  end

  # instance_method on self.class: the class is the receiver's at run time
  class ImBase
    def brew = 1
    def brew_owner = self.class.instance_method(:brew).owner
    def brew_bound = self.class.instance_method(:brew).bind_call(self)
  end

  class ImA < ImBase; end

  class ImB < ImBase
    def brew = 2
  end

  class ImC < ImB; end
end

# several **splats (and a keyword between them) into named keywords and **rest: later keys win, in order (Homebrew's
# CurlDownloadStrategy#curl)
#: (*String, ?print_stdout: bool, ?timeout: Integer?, **untyped) -> String
def method_curl(*args, print_stdout: true, timeout: nil, **options) = "#{args} #{print_stdout} #{timeout.inspect} #{options}"

#: (Integer, Integer) -> Integer
def method_dup_underscore(_a, _a) = _a

#: (Integer, *Integer) -> Integer
def method_dup_underscore_rest(_a, *_a) = _a

module MethodTests
  class ToProcDoubler
    attr_reader :conversions

    def initialize = @conversions = 0

    def to_proc
      @conversions += 1
      proc { |x| x * 2 }
    end
  end

  class ToProcBlockArgTest < Minitest::Test
    def test_block_arg_user_to_proc
      d = ToProcDoubler.new
      assert_equal [2, 4, 6], [1, 2, 3].map(&d)
      assert_equal 1, d.conversions
      o = [ToProcDoubler.new, 1][0]
      assert_equal [2], [1].map(&o)
    end

    # MRI evaluates the receiver and arguments, then calls to_proc
    def test_block_arg_user_to_proc_order
      log = []
      d = ToProcDoubler.new
      xs = [(log << :arg; 1)].map(&(log << :obj; d))
      assert_equal [2], xs
      assert_equal %i[arg obj], log
      assert_equal 1, d.conversions
    end
  end

  # `yield(*xs)`: the block takes the elements, `{ (*T) -> R }`, and a tail yield is the method's value (decision 363)
  class SplatYielder
    def m(*a)
      yield(*a)
    end

    def k(*a)
      yield(*a, 9)
    end

    def never(*a)
      yield(*a)
    end
  end

  class SplatYieldTest < Minitest::Test
    def test_yield_splat
      y = SplatYielder.new
      assert_equal 3, y.m(1, 2) { |x, z| x + z }
      assert_equal 1, y.m(1, 2) { |x| x }
      assert_equal [1, 2], y.m(1, 2) { |*r| r }
      assert_equal [4, 9], y.k(4) { |x, z| [x, z] }
    end
  end
end

module MethodTests
  # decision 364: a block to a method that never yields is ignored; a reassigned &block keeps yield on the block; a
  # `:name.to_proc` kept in a variable, a Hash or an Array (decision 305)
  class MethodSymbolProcTest < Minitest::Test
    TABLE = { up: :upcase.to_proc, down: :downcase.to_proc }.freeze

    def apply(x, fn) = fn.call(x)

    def test_call
      up = :upcase.to_proc
      assert_equal %w[A B C], [up.call("a"), up.("b"), up["c"]]
      assert_equal ["A", "B"], ["a", "b"].map(&up)
      assert_equal 6, [1, 2, 3].inject(&:+.to_proc)
      assert_equal 3, :+.to_proc.call(1, 2)
      assert_equal %w[X y], [TABLE[:up].call("x"), TABLE.fetch(:down).call("Y")]
      assert_equal ["Z", "3"], [apply("z", :upcase.to_proc), apply(3, :to_s.to_proc)]
      assert_equal "Q", (:strip.to_proc >> :upcase.to_proc).call(" q ")
      assert_equal "HI!", [:strip.to_proc, :upcase.to_proc, ->(s) { "#{s}!" }].reduce(" hi ") { |acc, fn| fn.call(acc) }
    end

    def test_what_it_is
      up = :upcase.to_proc
      assert_equal [-2, true, [[:req], [:rest]]], [up.arity, up.lambda?, up.parameters]
      assert up == :upcase.to_proc
      assert :upcase.to_proc == :upcase.to_proc
      refute up == :downcase.to_proc
    end

    def test_errors
      up = :upcase.to_proc
      assert_equal "no receiver given", assert_raises(ArgumentError) { up.call }.message
      assert_raises(NoMethodError) { up.call(1) }
    end
  end

  # proc literal for an untyped (*untyped) Proc takes any count; Proc literals answer lambda?/arity/parameters
  class NoYield
    def plain(x) = x + 1

    def ze(&block)
      block = proc { block }
      yield
    end
  end

  class ProcInfoTest < Minitest::Test
    def test_ignored_block
      assert_equal 2, NoYield.new.plain(1) { raise "never" }
    end

    def test_reassigned_block_param
      assert_equal 3, NoYield.new.ze { 3 }
    end

    def test_proc_literal_info
      assert_equal [[:opt, :x], [:opt, :y]], proc { |x, y| }.parameters
      assert_equal [[:req, :x], [:opt, :y]], ->(x, y = 1) {}.parameters
      assert_equal [[:keyreq, :k], [:key, :o], [:keyrest, :kr], [:block, :b]], proc { |k:, o: 1, **kr, &b| }.parameters
      assert_equal [], proc {}.parameters
      assert_equal [0, -2, 2, -1, 0], [proc { |x = 1| }.arity, ->(x, y = 1) {}.arity, proc { _1 + _2 }.arity, ->(x: 1) {}.arity, proc { |x: 0| }.arity]
      assert_equal [false, true, true], [proc {}.lambda?, -> {}.lambda?, lambda {}.lambda?]
    end
  end
end

module MethodTests
  # decision 365: a used tail yield is the method's value, a used core each its receiver, as MRI's
  class TailValues
    def m(a) = yield(a)

    def n(a) = yield(a)

    def last_each(xs)
      xs.each { |x| x }
    end

    def quiet(xs)
      xs.each { |x| x }
    end
  end

  class TailValueTest < Minitest::Test
    def test_tail_yield_and_each_values
      t = TailValues.new
      ary = [1, 2]
      assert_same ary, t.m(ary) { |a| a }
      assert_equal 3, t.n(1) { |a| a + 2 }
      assert_equal [7, 8], t.last_each([7, 8])
      r = [7].each_with_index { |x, i| x + i }
      assert_equal [7], r
      assert_equal [5], [5].send(:each) { |x| x }
      t.quiet([1])
    end
  end
end

module MethodTests
  # decision 367: MRI's split of a proc's arguments over leading, optional, rest and trailing names
  class ProcArgSplit
    def m(a) = yield(a)
  end

  class ProcArgSplitTest < Minitest::Test
    def test_proc_argument_split
      s = ProcArgSplit.new
      assert_equal [1, 5, 6, nil, nil], s.m([1]) { |a, b = 5, c = 6, d, e| [a, b, c, d, e] }
      assert_equal [1, 2, 6, 3, 4], s.m([1, 2, 3, 4]) { |a, b = 5, c = 6, d, e| [a, b, c, d, e] }
      assert_equal [1, 2, [3, 4, 5], 6, 7], s.m([1, 2, 3, 4, 5, 6, 7]) { |a, b = 5, *c, d, e| [a, b, c, d, e] }
      assert_equal [1, [], 2, nil], proc { |a, *b, c, d| [a, b, c, d] }.call(1, 2)
      assert_equal [[:opt, :a], [:rest, :b], [:opt, :c]], proc { |a, *b, c| }.parameters
    end
  end

  # decision 546: a proc literal's call splats a lone Array across its parameters
  # A proc is not strict: a lone Array spreads over several names, extra values go, missing ones are nil.
  class ProcLooseTest < Minitest::Test
    def bare(idx) = [proc { 7 }, lambda { 8 }, 3][idx]
    def run_with(callee, *args) = callee.call(*args)

    def test_no_parameters
      f = proc { 7 }
      assert_equal [7, 7, 7, 7], [f.call(1, 2), f.call([1, 2]), f.call, f.yield(1)]
      assert_equal 8, f.call(3) + 1
      assert_equal [7, 7, 8], [run_with(bare(0), 1, 2), run_with(bare(0)), run_with(bare(1))]
      e = assert_raises(ArgumentError) { run_with(bare(1), 1) }
      assert_equal "wrong number of arguments (given 1, expected 0)", e.message
    end

    class Spreads
      def to_ary = [1, 2]
    end

    class Holder
      def initialize(&blk) = @blk = blk
      def go = @blk.call([1, 5, 6])
    end

    def yielded = yield([1, 5, 6])
    def called(&blk) = blk.call([1, 5, 6])
    def passed(*xs, &blk) = blk.call(*xs)
    def mapped(&) = [[1, 2], [3, 4]].map(&)

    def test_optionals_and_rest
      q = proc { |a, b = 2, *c| [a, b, c] }
      assert_equal [[1, 5, [6]]] * 5, [q.call([1, 5, 6]), q.call([1, 5, 6]), q[[1, 5, 6]], q.yield([1, 5, 6]), q === [1, 5, 6]]
      assert_equal [[1, 2, []], [nil, 2, []], [7, 2, []], [1, 2, [3]]], [q.call([1]), q.call([]), q.call(7), q.call(1, 2, 3)]
      assert_equal [[1, 2], 3], proc { |*a, b| [a, b] }.call([1, 2, 3])
      assert_equal [1, [2, 3], 4], proc { |a, *b, c| [a, b, c] }.call([1, 2, 3, 4])
      assert_equal [1, 2, 3], proc { |(a, b), c| [a, b, c] }.call([[1, 2], 3])
    end

    def test_whole
      assert_equal [[1, 2], []], proc { |a = 5, *b| [a, b] }.call([1, 2])
      assert_equal [[1, 5, 6], []], yielded { |a = 5, *b| [a, b] }
      assert_equal [[1, 5, 6]], proc { |*a| a }.call([1, 5, 6])
    end

    def test_counts
      q = proc { |a, b| [a, b] }
      assert_equal [[1, nil], [1, 2], [1, 2], [1, nil], [7, 8]], [q.call(1), q.call(1, 2, 3), q.call(*[1, 2, 3]), q.call(*[1]), q.call(*[[7, 8]])]
      assert_equal 1, proc { |a| a }.call(1, 2)
    end

    def test_blocks
      assert_equal [1, 5, [6]], called { |a, b = 2, *c| [a, b, c] }
      assert_equal [1, [5, 6]], called { |a, *c| [a, c] }
      assert_equal [[1, 5], 6], called { |*a, b| [a, b] }
      assert_equal [1, 5], called { |a, b| [a, b] }
      assert_equal [1, 5, 6], called { |a| a }
      assert_equal [1, 5, [6]], yielded { |a, b = 2, *c| [a, b, c] }
      assert_equal [1, [2]], passed([1, 2]) { |a, *b| [a, b] }
      assert_equal [[1, 2, []], [3, 4, []]], mapped { |a, b = 9, *c| [a, b, c] }
      assert_equal [1, [5, 6]], Holder.new { |a, *b| [a, b] }.go
    end

    def test_untyped
      qs = [proc { |a, b = 2, *c| [a, b, c] }, proc { |a, b| [a, b] }, proc { |a, b, *c| [a, b, c] }, proc { |a| a }]
      assert_equal [[1, 5, [6]], [1, 5], [1, 5, [6]], [1, 5, 6]], qs.map { |q| q.call([1, 5, 6]) }
      assert_equal [[1, 2, []], [1, 2], [1, 2, []], 1], qs.map { |q| q.call(1, 2) }
      assert_equal [[nil, 2, []], [nil, nil], [nil, nil, []], nil], qs.map { |q| q.call(*[]) }
    end

    # A lambda beside a proc stays strict, in one variable, one Array or one method's result.
    def test_proc_or_lambda
      qs = [proc { |a, *b| [a, b] }, ->(a, *b) { [a, b] }]
      assert_equal [[1, [2]], [[1, 2], []]], qs.map { |q| q.call([1, 2]) }
      assert_equal [1, 2], either(true).call([1, 2])
      assert_equal [1, nil], either(true).call(1)
      assert_equal [1, 2], either(false).call(1, 2)
      assert_raises(ArgumentError) { either(false).call([1, 2]) }
    end

    def either(loose) = loose ? proc { |a, b| [a, b] } : ->(a, b) { [a, b] }

    def test_to_ary
      assert_equal [1, 2], proc { |a, b| [a, b] }.call(Spreads.new)
      assert_equal [1, 2, []], proc { |a, b = 5, *c| [a, b, c] }.call(Spreads.new)
    end

    def test_held_literal
      q = proc { |a, b = 2, *c| [a, b, c] }
      l = lambda { |a, b| [a, b] }
      assert_equal [false, -2, [%i[opt a], %i[opt b], %i[rest c]]], [q.lambda?, q.arity, q.parameters]
      assert_equal [true, 2, [%i[req a], %i[req b]]], [l.lambda?, l.arity, l.parameters]
    end
  end

  class ProcCallSplatTest < Minitest::Test
    def test_proc_call_splats_a_lone_array
      pr = proc { |a, *d| [a, d] }
      assert_equal [nil, []], pr.call([])
      assert_equal [1, [2]], pr.call([1, 2])
      maybe = proc { |a, *d| [a, d] }
      maybe = nil if ARGV.size > 99
      assert_equal [nil, []], maybe.call([])
      assert_equal [1, 2], proc { |a, b| [a, b] }.call([1, 2])
      assert_equal [[1, 2]], proc { |*r| r }.call([1, 2])
      assert_equal [1, 2], proc { |a| a }.call([1, 2])
      assert_equal [[1, 2], []], ->(a, *d) { [a, d] }.call([1, 2])
      assert_equal [5, []], proc { |a, *d| [a, d] }.call(5)
      h = {} #: Hash[Symbol, untyped]
      h[:k] = [7, 8, 9]
      assert_equal [7, [8, 9]], proc { |a, *d| [a, d] }.call(h[:k])
    end
  end
end

module MethodTests
  # decision 369: nested destructuring parameters, keyword parameters a method yields none to, `|a = nil|`
  class NestedBlockParams
    def m(*a) = yield(*a)
    def one(a) = yield(a)
    def other(a) = yield(a)
  end

  class NestedBlockParamsTest < Minitest::Test
    def test_nested_and_keyword_block_params
      y = NestedBlockParams.new
      assert_equal [1, 2, 3, nil], y.m(1, [2, 3]) { |a, (b, (c, d))| [a, b, c, d] }
      assert_equal [1, 2, nil, 3], y.m(1, [2, 3]) { |a, ((b, c), d)| [a, b, c, d] }
      assert_equal [1, [2, 3], 4, 5, 6], proc { |(a, *b, c), d, e| [a, b, c, d, e] }.call([1, 2, 3, 4], 5, 6)
      assert_equal [[1, 2], :b, :c], y.one([1, 2]) { |a, b: :b, c: :c| [a, b, c] }
      assert_equal [[1, 2], {}], y.one([1, 2]) { |a, **k| [a, k] }
      assert_equal [[{ "a" => 10 }]], y.other(["a" => 10]) { |a = nil| [a] }
    end
  end
end

module MethodTests
  # Proc#parameters: one entry per parameter with its kind (lambda kinds, as rugaroo's lambda? answers; a Go func has no
  # names, so only the kinds and the count are MRI's here).
  class ProcParametersTest < Minitest::Test
    def test_parameter_kinds_and_count
      two = ->(a, b) { a + b }
      splat = ->(a, *rest) { [a, rest] }
      assert_equal 2, two.parameters.size
      assert_equal %i[req req], two.parameters.map(&:first)
      assert_equal %i[req rest], splat.parameters.map(&:first)
      assert_equal 2, two.parameters.map(&:last).uniq.size
    end
  end

  # A repeated `_` name (Ruby allows it): plain parameters bind the first argument, destructuring tuples bind after them.
  class RepeatedUnderscoreParamTest < Minitest::Test
    def test_def
      assert_equal 1, method_dup_underscore(1, 2)
      assert_equal 1, method_dup_underscore_rest(1, 2, 3)
      assert_equal [[:req, :_a], [:req, :_a]], method(:method_dup_underscore).parameters
    end

    def test_block
      assert_equal [1], [[1, 2]].map { |_x, _x| _x }
      assert_equal [1], [[1, 2, 3]].map { |_y, *_y| _y }
      assert_equal [2], [[[1, 2], 3]].map { |(_z, _z), _w| _z }
      assert_equal [2], [[1, [2, 3]]].map { |_z, (_z, _w)| _z }
      assert_equal 1, proc { |_a, _a| _a }.call(1, 2)
    end
  end
end

# A literal define_method at the top level is a public Object method, unlike a top-level def.
define_method(:method_dm_zero) { 0 }
define_method(:method_dm_one) { |arg| arg }

module MethodTests
  # define_method with a Symbol literal and a literal block compiles as a def: return and next leave the method.
  class DefineMethodHost
    define_method(:pick) do |a, b = 2|
      return a + b if a > 0
      next -1 if a == 0

      a * b
    end

    private

    define_method(:secret) { 41 }

    public

    def reveal = secret + 1
  end

  class DefineMethodTest < Minitest::Test
    def test_top_level
      assert_equal 0, method_dm_zero
      assert_equal 123, method_dm_one(123)
      assert_equal 0, 5.method_dm_zero
      assert Object.public_method_defined?(:method_dm_zero)
    end

    def test_class_body
      h = DefineMethodHost.new
      assert_equal 3, h.pick(1)
      assert_equal(-1, h.pick(0))
      assert_equal(-9, h.pick(-3, 3))
      assert_equal 42, h.reveal
      assert DefineMethodHost.private_method_defined?(:secret)
    end
  end
end

module MethodTests
  class ProcFromBlockArgTest < Minitest::Test
    def test_proc_of_lambda_is_the_lambda
      l = ->(x, y) { [x, y] }
      pr = proc(&l)
      assert pr.lambda?
      assert pr.equal?(l)
      assert_equal [1, 2], pr.call(1, 2)
    end

    def test_proc_of_optional_lambda
      plus = ->(x, y) { x + y }
      plus = nil if ARGV.size > 99
      pr = proc(&plus)
      assert pr.lambda?
      assert_equal 3, pr.call(1, 2)
    end

    def test_proc_new_of_lambda
      l = ->(x) { x * 2 }
      pr = Proc.new(&l)
      assert pr.lambda?
      assert_equal 4, pr.call(2)
    end

    def test_kernel_proc_of_lambda
      join = ->(a, b) { "#{a}#{b}" }
      pr = Kernel.proc(&join)
      assert_equal "xy", pr.call("x", "y")
    end

    def test_proc_of_nil_raises
      none = ->(x) { x }
      none = nil if ARGV.size < 99
      raised = begin
        proc(&none)
        nil
      rescue ArgumentError => e
        e.class
      end
      assert_equal ArgumentError, raised
    end
  end

  # The instance-method version, and a top-level def a subclass redefines (decision 571).
  class MethodKernelBase
    def go = rand(1)
    def fmt = format("%d", 1)
    def top = method_kernel_top
  end

  class MethodKernelSub < MethodKernelBase
    def rand(_n) = :sub
    def format(*) = :sub
    def method_kernel_top = 2
  end

  class MethodKernelDeep < MethodKernelSub; end

  class MethodKernelShadowTest < Minitest::Test
    def test_a_bare_kernel_call_follows_the_object_class
      assert_equal 0, MethodKernelBase.new.go
      assert_equal "1", MethodKernelBase.new.fmt
      assert_equal :sub, MethodKernelSub.new.go
      assert_equal :sub, MethodKernelSub.new.fmt
      assert_equal :sub, MethodKernelDeep.new.go
    end

    def test_a_top_level_def_a_subclass_redefines
      assert_equal 1, MethodKernelBase.new.top
      assert_equal 2, MethodKernelSub.new.top
      assert_equal 2, MethodKernelDeep.new.top
    end
  end
end

#: (untyped) -> untyped
def method_call2(m) = m.call(ArgumentError, "bad")

module MethodTests
  # #245: Kernel functions (raise, fail, exit, abort) as Method targets on main (decision 141)
  class KernelFunctionMethodTest < Minitest::Test
    def test_raise_and_fail
      msg = nil
      begin
        method_call2(method(:raise))
      rescue ArgumentError => e
        msg = e.message
      end
      assert_equal "bad", msg
      begin
        method(:fail).call(IndexError.new("idx"))
      rescue IndexError => e
        msg = e.message
      end
      assert_equal "idx", msg
      begin
        send(:raise, ArgumentError, "s")
      rescue ArgumentError => e
        msg = e.message
      end
      assert_equal "s", msg
      assert_equal(-1, method(:raise).arity)
    end

    def test_exit_and_abort
      st = nil
      begin
        method(:exit).call(3)
      rescue SystemExit => e
        st = e.status
      end
      assert_equal 3, st
      begin
        method(:abort).call
      rescue SystemExit => e
        st = e.status
      end
      assert_equal 1, st
    end
  end
end

#: () -> Integer
def method_kernel_top = 1

module MethodTests
  class PostParams
    def splat_then_req(*a, b) = [a, b]
  end

  # an UnboundMethod over a method with post parameters converts its receiver before the call
  class UnboundPostParamsTest < Minitest::Test
    def test_parameters_and_bind_call
      um = PostParams.instance_method(:splat_then_req)
      assert_equal [[:rest, :a], [:req, :b]], um.parameters
      assert_equal [[1, 2], 3], um.bind_call(PostParams.new, 1, 2, 3)
    end
  end

  class SplatScalarTest < Minitest::Test
    def method_splat_two(a, b = 5) = [a, b]

    def test_splat_of_a_non_array
      flag = true
      assert_equal [1, true], method_splat_two(1, *flag)
      r = 1..2
      assert_equal [1, 2], method_splat_two(*r)
      sym = :s
      assert_equal [:s, 5], method_splat_two(*sym)
    end
  end
end

# stacked `#:` lines are rbs-inline overloads: one body under the merged arms, each call's result its arm's (decision 580)
#: (Integer) -> Integer
#: (String) -> String
def method_dbl(x) = x * 2

module MethodTests
  class OverloadBox
    #: () -> Integer
    #: (Integer) -> Integer
    def inc(n = 0) = n + 1

    #: (Integer) -> Integer
    #: (Float) -> Float
    def half(x) = x / 2

    #: (Integer) -> Integer
    #: (String) -> String
    def self.thrice(x) = x * 3

    class << self
      #: String?
      attr_accessor :mode
    end
  end

  # a `#: T` on the line above attr_* types its attributes as the trailing form does (decision 580)
  module LeadLabel
    #: String
    attr_accessor :label
  end

  class LeadPerson
    include LeadLabel

    #: String
    attr_reader :first, :last
    #: Integer
    attr_writer :age
    #: Integer?
    attr_accessor :height

    def initialize(first, last)
      @first = first
      @last = last
      @age = 0
      @height = nil
      @label = ""
    end

    def age_next = @age + 1
  end

  class InlineOverloadTest < Minitest::Test
    def test_top_level_overload
      assert_equal 7, method_dbl(3) + 1
      assert_equal "AA", method_dbl("a").upcase
    end

    def test_method_overload
      b = OverloadBox.new
      assert_equal 1, b.inc
      assert_equal 5, b.inc(4)
      assert_equal 3, b.half(7)
      assert_in_delta 3.5, b.half(7.0)
      assert_equal 10, OverloadBox.thrice(3) + 1
      assert_equal "XXX", OverloadBox.thrice("x").upcase
      OverloadBox.mode = "fast"
      assert_equal 4, OverloadBox.mode.to_s.size
    end

    def test_leading_attr_type
      pr = LeadPerson.new("a", "b")
      assert_equal "AB", (pr.first + pr.last).upcase
      pr.age = 4
      assert_equal 5, pr.age_next
      assert_nil pr.height
      pr.height = 180
      assert_equal 181, (pr.height || 0) + 1
      pr.label = "lbl"
      assert_equal 3, pr.label.size
    end
  end
end

# Proc#curry and Method#curry: nested closures made at compile time, no annotation (#309).
module MethodTests
  class CurryTest < Minitest::Test
    def curry_note(x)
      (@curry_notes ||= []) << x
      x
    end

    def curry_first(f) = f[1]
    def curry_pair(f, x, y) = f.call(x, y)
    def curry_scaled(n) = ->(a, b) { a * b + n }.curry
    def curry_mul(a, b) = a * b
    def curry_optional(a, b = 2, *rest) = [a, b, rest]

    def test_one_argument_at_a_time
      add = ->(a, b, c) { a + b + c }
      assert_equal 6, add.curry[1][2][3]
      assert_equal 6, add.curry.(1).(2).(3)
      assert_equal 6, add.curry.call(1).call(2).call(3)
      assert_equal 6, add.curry(3)[1][2][3]
    end

    def test_several_at_once
      c = ->(a, b, c) { a + b + c }.curry
      assert_equal [6, 6, 6], [c[1, 2][3], c[1][2, 3], c[1, 2, 3]]
      assert_equal 6, c[][1][2][3]
    end

    def test_a_partial_application_is_reused
      add = ->(a, b, c) { a + b + c }
      c = add.curry
      five = c[2][3]
      add = nil
      assert_nil add
      assert_equal [6, 15, 5], [five[1], five[10], five.(0)]
      assert_equal 3, c[1][1][1]
    end

    def test_what_it_answers_about_itself
      c = ->(a, b) { a + b }.curry
      assert_equal [-1, true, true], [c.arity, c.lambda?, c.is_a?(Proc)]
      assert_equal 3, c.curry[1][2]
    end

    def test_other_procs
      assert_equal [1, 2], proc { |a, b| [a, b] }.curry[1][2]
      assert_equal [[1, 2], 3], proc { |a, b| [a, b] }.curry[[1, 2]][3]
      assert_equal 2, lambda { |a, b| a - b }.curry[5][3]
      assert_equal 2, ->(x) { x + 1 }.curry[1]
      assert_equal "A", lambda(&:upcase).curry["a"]
      assert_equal 5, -> { 5 }.curry.call
      nested = ->(a) { ->(b) { a - b } }
      assert_equal [3, 3], [nested[5][2], nested.curry[5][2]]
    end

    def test_rest_parameters
      r = ->(a, *b) { [a, b] }
      assert_equal [1, []], r.curry[1]
      assert_equal [1, [2, 3]], r.curry(3)[1][2][3]
      assert_equal [1, [2, 3]], r.curry(3)[1, 2][3]
    end

    def test_methods
      assert_equal [12, 12, 12], [method(:curry_mul).curry[3][4], method(:curry_mul).curry[3, 4], method(:curry_mul).curry(2)[3][4]]
      assert_equal [1, 2, []], method(:curry_optional).curry[1]
    end

    def test_as_a_block_and_passed_on
      times = ->(a, b) { a * b }.curry
      assert_equal [2, 4], [1, 2].map(&times[2])
      add = ->(a, b, c) { a + b + c }.curry
      assert_equal 6, curry_first(add)[2][3]
      assert_equal 6, curry_first(add)[2, 3]
      assert_equal 7, curry_pair(add, 1, 2).call(4)
      assert_equal 7, curry_scaled(1)[2][3]
      table = { add: add, mul: ->(a, b, c) { a * b * c }.curry }
      assert_equal([6, 24], [table[:add][1][2][3], table[:mul][2, 3][4]])
    end

    def test_arguments_run_in_order
      k = ->(a, b) { a * 10 + b }.curry
      i = 0
      assert_equal 12, k[i += 1][i += 1]
      i = 0
      assert_equal 12, k[i += 1, i += 1]
      assert_equal 34, k[curry_note(3), curry_note(4)]
      assert_equal [3, 4], @curry_notes
    end
  end
end

module MethodTests
  # A Method given as a block takes every value yielded, its optional and rest parameters too (decision 141).
  class MethodBlockTest < Minitest::Test
    def setup = @log = []

    def rest(*a) = @log << a
    def opt(a, b = 7) = @log << [a, b]
    def kw(a, k: 5) = @log << [a, k]
    def req(a) = @log << a

    def test_each
      [3, 4].each(&method(:rest))
      m = method(:opt)
      [3, 4].each(&m)
      k = method(:kw)
      [3].each(&k)
      q = method(:req)
      [9].each(&q)
      assert_equal [[3], [4], [3, 7], [4, 7], [3, 5], 9], @log
    end

    def test_puts_as_a_block
      m = method(:puts)
      out, = capture_io { [3, 4].each(&m) }
      assert_equal "3\n4\n", out
    end

    def test_two_values
      m = method(:opt)
      r = method(:rest)
      %w[a b].each_with_index(&m)
      %w[a].each_with_index(&r)
      %w[a b].each_with_index.map(&m)
      { a: 1 }.each(&r)
      assert_equal [["a", 0], ["b", 1], ["a", 0], ["a", 0], ["b", 1], [[:a, 1]]], @log
    end

    def test_to_proc_and_map
      m = method(:opt)
      pr = m.to_proc
      pr.call(1)
      pr.call(1, 2)
      [5].map(&pr)
      m.unbind.bind(self).call(6, 8)
      assert_equal [[1, 7], [1, 2], [5, 7], [6, 8]], @log
      assert_equal [-2, -1, -1], [pr.arity, method(:rest).to_proc.arity, "ab".method(:center).to_proc.arity]
    end

    def test_compose
      size = ->(a) { a.size }
      add = ->(x) { x + 1 }
      assert_equal [1, 2], [(method(:rest) >> size).call(3), (method(:opt) << add).call(3).size]
      assert_equal [[3], [4, 7]], @log
      assert_equal 3, (add >> method(:opt)).call(4).size
    end

    def test_match
      m = /(\d)/.method(:match)
      assert_equal ["1", nil, true], [m.call("a1")[1], m.call("zz"), /x/.method(:match?).call("x")]
      assert_equal ["1", nil, "3"], %w[a1 b c3].map(&m).map { |r| r && r[1] }
      q = "a1".method(:match)
      assert_equal "1", q.call(/\d/)[0]
    end

    def make_block
      @log << :make
      ->(x) { @log << x }
    end

    def test_a_block_expression_runs_once
      [1].map(&make_block)
      [2].each(&make_block)
      assert_equal [:make, 1, :make, 2], @log
    end

    def test_splat_call
      m = method(:opt)
      m.call(*[1, 2])
      m[*[4]]
      assert_equal [[1, 2], [4, 7]], @log
    end
  end

  # Decision 414: a yield last in the block of a core method that takes its block's value is a used value.
  class YieldInValueBlockTest < Minitest::Test
    def bump!(h)
      h.transform_values! { |v| yield v }
    end

    def rename!(h)
      h.transform_keys! { |k| yield k }
    end

    def cut(xs)
      xs.slice_before { |v| yield v }
    end

    def cut_after(xs)
      xs.slice_after { |v| yield v }.to_a
    end

    def runs(xs)
      xs.chunk { |v| yield v }.to_a
    end

    def matching(xs, pat)
      xs.grep(pat) { |v| yield v }
    end

    def others(xs, pat)
      xs.grep_v(pat) { |v| yield v }
    end

    def ends(xs)
      xs.minmax { |a, b| yield a, b }
    end

    def numbered(xs)
      xs.map.with_index(1) { |v, i| yield v, i }
    end

    def numbered_each(xs)
      xs.each.with_index(1) { |v, i| yield v, i }
    end

    def test_values
      assert_equal({ a: 2 }, bump!({ a: 1 }) { |v| v + 1 })
      assert_equal({ aa: 1 }, rename!({ a: 1 }) { |k| :"#{k}#{k}" })
      assert_equal [[1], [2, 3]], cut([1, 2, 3]) { |v| v == 2 }.to_a
      assert_equal [[1, 2], [3]], cut_after([1, 2, 3]) { |v| v == 2 }
      assert_equal [[false, [1]], [true, [2]]], runs([1, 2]) { |v| v == 2 }
      assert_equal %w[az], matching(%w[a b], /a/) { |v| v + "z" }
      assert_equal %w[bz], others(%w[a b], /a/) { |v| v + "z" }
      assert_equal [3, 1], ends([1, 2, 3]) { |a, b| b <=> a }
      assert_equal [5, 12], numbered([5, 6]) { |v, i| v * i }
      seen = []
      numbered_each([5, 6]) { |v, i| seen << (v * i) }
      assert_equal [5, 12], seen
    end
  end

  # A splat into a lambda with a fixed number of parameters: its count is checked when the call runs.
  class ProcSplatTest < Minitest::Test
    #: (untyped) -> untyped
    def untyped(x) = x

    def test_fixed_parameters
      f = ->(a, b) { [b, a] }
      a = [3, 4]
      assert_equal [[4, 3], [2, 1], [4, 3], [4, 3]], [f.call(*a), f.call(*[1, 2]), f.(*a), f[*a]]
      assert_equal [3, 9], f.call(9, *a.first(1))
      h = { swap: f, one: ->(x) { x } }
      assert_equal [4, 3], h[:swap].call(*a)
      assert_equal [4, 3], h.fetch(:swap).call(*a)
      assert_equal 1, h[:one].call(*[1])
    end

    def test_union_receivers
      a = [3, 4]
      g = [->(a, b) { [b, a] }, 1][0]
      assert_equal [[4, 3], [4, 3], [4, 3]], [g.call(*a), g.(*a), g[*a]]
      o = [->(a, b) { [b, a] }, nil][0]
      assert_equal [4, 3], o.call(*a)
      assert_equal [4, 3], o&.call(*a)
    end

    def test_wrong_count
      f = ->(a, b) { [b, a] }
      few = [1]
      e = assert_raises(ArgumentError) { f.call(*few) }
      assert_equal "wrong number of arguments (given 1, expected 2)", e.message
      assert_raises(ArgumentError) { f.call(1, 2, *few) }
    end

    # The elements are Integers, the rest untyped values.
    def test_rest
      a = [3, 4]
      g = ->(*r) { r }
      assert_equal [[3, 4], [0, 3, 4], [1, 2]], [g.call(*a), g.call(0, *a), g[*[1, 2]]]
      assert_equal [3, 4], untyped(g).call(*a)
      assert_equal [4, 3], untyped(->(x, y) { [y, x] }).call(*a)
    end
  end

  # lambda? where the source shows the literal: in a local, an alias of it, a constant, a composition.
  class LambdaQTest < Minitest::Test
    KEPT = proc { |x| x }
    MADE = ->(x) { x }

    def own_block(&block) = block.lambda?

    def test_kept
      a = proc { |x| x }
      b = Proc.new { 1 }
      c = lambda { |x| x }
      d = ->(x) { x }
      y = a
      assert_equal [false, false, true, true, false], [a.lambda?, b.lambda?, c.lambda?, d.lambda?, y.lambda?]
      assert_equal [false, true], [KEPT.lambda?, MADE.lambda?]
      assert_equal [1, 1, 1, 1, 1], [a.call(1), b.call, c.call(1), d.call(1), y.call(1)]
      assert_equal [false, true, true, false], [(a >> c).lambda?, (c >> a).lambda?, (a << c).lambda?, (c << a).lambda?]
      assert_equal [false, true], [proc(&a).lambda?, proc(&c).lambda?]
      assert_equal [false, true], [a.dup.lambda?, c.clone.lambda?]
      assert_equal [false], [1].map { a.lambda? }
    end

    def test_own_block
      refute own_block { |x| x }
    end
  end

  class AliasBase
    #: () -> Integer
    def one = 1
    alias uno one
    alias_method :eins, :uno

    #: () -> Integer
    def other = 1
  end

  class AliasSub < AliasBase
    alias mine one

    #: () -> Integer
    def one = 2
  end

  class AliasUnused < AliasBase
    #: () -> Integer
    def one = 3
  end

  # An alias is == to its original: MRI compares the definition, not the name.
  class AliasEqualTest < Minitest::Test
    def test_user_methods
      a = AliasBase.new
      assert_equal [true, true, false], [a.method(:one) == a.method(:uno), a.method(:one) == a.method(:eins), a.method(:one) == a.method(:other)]
      assert_equal [true, true], [a.method(:one).eql?(a.method(:uno)), a.method(:one).hash == a.method(:uno).hash]
      refute_equal a.method(:one), AliasBase.new.method(:uno)
      assert_equal [:one, :uno], [a.method(:one).name, a.method(:uno).name]
      assert_equal 1, [a.method(:one), a.method(:uno)].uniq.size
    end

    def test_inherited
      b = AliasSub.new
      assert_equal [false, true, true], [b.method(:mine) == b.method(:one), b.method(:mine) == b.method(:uno), b.method(:uno) == b.method(:eins)]
      assert_equal AliasBase.instance_method(:one), AliasSub.instance_method(:mine)
      assert_equal AliasBase.instance_method(:one), AliasSub.instance_method(:uno)
      refute_equal AliasBase.instance_method(:one), AliasSub.instance_method(:one)
    end

    def test_core_methods
      assert String.instance_method(:size) == String.instance_method(:length)
      assert String.instance_method(:to_s) == String.instance_method(:to_str)
      assert String.instance_method(:next) == String.instance_method(:succ)
      refute String.instance_method(:upcase) == String.instance_method(:downcase)
      refute String.instance_method(:size) == String.instance_method(:bytesize)
      assert Integer.instance_method(:succ) == Integer.instance_method(:next)
      assert Integer.instance_method(:%) == Integer.instance_method(:modulo)
      refute Integer.instance_method(:to_i) == Integer.instance_method(:to_int)
      assert Float.instance_method(:abs) == Float.instance_method(:magnitude)
      assert Time.instance_method(:mon) == Time.instance_method(:month)
      assert Time.instance_method(:gmtime) == Time.instance_method(:utc)
      assert Complex.instance_method(:arg) == Complex.instance_method(:phase)
      assert Symbol.instance_method(:id2name) == Symbol.instance_method(:to_s)
      assert File.method(:delete) == File.method(:unlink)
      assert Regexp.method(:escape) == Regexp.method(:quote)
      assert Dir.method(:pwd) == Dir.method(:getwd)
      a = [1]
      assert a.method(:size) == a.method(:length)
      assert a.method(:to_s) == a.method(:inspect)
    end
  end
end

module MethodTests
  # A default is for an argument that was not given: a nil that was stays nil.
  class OptionalBlockParamTest < Minitest::Test
    def yield_array = yield([1, nil])
    def yield_two = yield(1, nil)
    def yield_one = yield(1)

    def test_proc_and_lambda
      pr = proc { |a, b = 3| [a, b] }
      assert_equal [[1, nil], [1, nil], [1, 3], [1, 3], [1, 2]], [pr.call(1, nil), pr.call([1, nil]), pr.call(1), pr.call([1]), pr.(1, 2, 3)]
      la = ->(a, b = 3) { [a, b] }
      assert_equal [[1, nil], [1, 3], [[1, 2], 3]], [la.call(1, nil), la.call(1), la.call([1, 2])]
      e = assert_raises(ArgumentError) { la.call }
      assert_equal "wrong number of arguments (given 0, expected 1..2)", e.message
      lb = lambda { |a, b = (a + 1), *c, d| [a, b, c, d] }
      assert_equal [[1, 2, [], 5], [1, 2, [3], 4]], [lb.call(1, 5), lb.call(1, 2, 3, 4)]
      e = assert_raises(ArgumentError) { lb.call(1) }
      assert_equal "wrong number of arguments (given 1, expected 2+)", e.message
      assert_equal [3, 6], [->(a, b = 2) { a + b }.curry[1], ->(a, b = 2) { a + b }.curry(2)[1][5]]
      typed = proc { |a, b = 3| a + b }
      assert_equal [4, 7], [typed.call(1), typed.call(2, 5)]
    end

    def test_blocks
      assert_equal [[1, nil], [2, 5], [3, 3]], [[1, nil], [2, 5], [3]].map { |a, b = 3| [a, b] }
      assert_equal [[1, 2], [3, 9]], [[1, 2], [3]].map { |a, b = 9| [a, b] }
      seen = []
      { a: nil }.each { |k, v = 9| seen << [k, v] }
      assert_equal [[:a, nil]], seen
      assert_equal [[1, nil], [1, nil], [1, 3]], [yield_array { |a, b = 3| [a, b] }, yield_two { |a, b = 3| [a, b] }, yield_one { |a, b = 3| [a, b] }]
    end

    def test_parameters
      assert_equal [[[:opt, :a], [:opt, :b]], [[:req, :a], [:opt, :b]]], [proc { |a, b = 3| a || b }.parameters, ->(a, b = 1) { a || b }.parameters]
      assert_equal [[:req, :a], [:opt, :b], [:rest, :c], [:req, :d]], ->(a, b = 1, *c, d) { [a, b, c, d] }.parameters
      assert_equal [[:opt, :a], [:keyreq, :r], [:key, :k], [:keyrest, :o]], proc { |a, k: 1, r:, **o| [a, k, r, o] }.parameters
      assert_equal [[:req, :x]], proc { |x| x }.parameters(lambda: true)
    end
  end

  # What a method asks of its own &blk is the literal's its caller wrote.
  class OwnBlockInfoTest < Minitest::Test
    class Hook
      attr_reader :arity
      def initialize(&block) = @arity = block.arity
      def self.make(&b) = new(&b)
    end

    def lam?(&blk) = blk.lambda?
    def arity(&blk) = blk.arity
    def maybe(&blk) = blk ? blk.arity : nil
    def params(&blk) = blk.parameters
    def outer(&blk) = [arity { |a, b| [a, b] }, arity(&blk), blk.arity]
    def by_arity(&blk) = blk.arity == 1 ? blk.call(5) : blk.call(5, 6)

    def test_block
      assert_equal [1, 2, -1, 1, 0], [arity { |x| x }, arity { |x, y| [x, y] }, arity { |*x| x }, arity { |x, y = 1| [x, y] }, arity { 1 }]
      assert_equal [2, 1, 1, nil], [arity { _1 + _2 }, arity { it }, maybe { |a| a }, maybe]
      assert_equal [[:opt, :x], [:opt, :y], [:rest, :z]], params { |x, y = 1, *z| [x, y, z] }
      assert_equal [10, 30], [by_arity { |x| x * 2 }, by_arity { |x, y| x * y }]
    end

    def test_passed_procs
      l = ->(x, y = 1) { [x, y] }
      pr = proc { |x, y| [x, y] }
      assert_equal [-2, true, [[:req, :x], [:opt, :y]]], [arity(&l), lam?(&l), params(&l)]
      assert_equal [2, false], [arity(&pr), lam?(&pr)]
      assert_equal [false, true, true], [lam? { 1 }, lam?(&-> { 1 }), lam?(&:upcase)]
      assert_equal [-2, [[:req], [:rest]]], [arity(&:upcase), params(&:upcase)]
    end

    def test_handed_on
      assert_equal [[2, 1, 1], 3, 2], [outer { |q| q }, Hook.new { |a, b, c| [a, b, c] }.arity, Hook.make { |a, b| [a, b] }.arity]
    end
  end

  # define_method given a proc by `&m` or as its second argument, and through the class's name (decision 638)
  class DefineMethodProcTest < Minitest::Test
    class Doubled
      TWICE = proc { |a| a * 2 }
      m = ->(a, b = 2) { return a if b == 9; [a, b, self.class] }
      define_method(:x, &m)
      define_method(:w, m)
      define_method(:twice, &TWICE)
      define_method(:lit, &proc { |a| a + size })
      def size = 3

      private

      define_method(:hid, &m)
      public
      def seen = hid(1, 9)
    end

    def test_it
      d = Doubled.new
      assert_equal [[4, 2, Doubled], 1, 8, 4, 1], [d.x(4), d.w(1, 9), d.twice(4), d.lit(1), d.seen]
      refute d.respond_to?(:hid)
      assert_equal 8, Outside.new.x(4)
      assert_equal 5, Outside.new.q
    end
  end
  class SplatIntoRestTest < Minitest::Test
    #: (*untyped) -> Array[untyped]
    def all(*xs) = xs

    #: (*Integer) -> Integer
    def total(*ns) = ns.sum

    #: (untyped) -> untyped
    def u(v) = v

    def test_range
      assert_equal [1, 2, 3], all(*(1..3))
      assert_equal 6, total(*(1..3))
      assert_equal 16, total(4, *(1..3), 6)
      assert_equal [], all(*(3..1))
      assert_equal %w[a b], all(*("a".."b"))
      assert_raises(RangeError) { all(*(1..)) }
    end

    def test_others
      assert_equal 5, total(*5)
      assert_equal [["a", 1]], all(*{ "a" => 1 })
      assert_equal [], all(*nil)
      assert_equal ["s"], all(*"s")
      assert_equal [1, 2], all(*u(1..2))
      assert_equal [1, 2], [*u(1..2)]
      assert_equal [1, 2], all(*[1, 2].each)
    end
  end

end

class MethodTestsOutside; end
method_tests_m = proc { |a| a * 2 }
MethodTestsOutside.define_method(:x, &method_tests_m)
MethodTestsOutside.define_method(:q) { 5 }
MethodTests::Outside = MethodTestsOutside
