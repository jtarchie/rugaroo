# rbs_inline: enabled

require "minitest/autorun"
require "stringio"

# Each must_/wont_ expectation passing, with minitest's assertion counts (decision 83).
describe "expectations" do
  let(:list) { [1, 2] } #: Array[Integer]

  it "compares values" do
    _(1 + 1).must_equal 2
    _(list).must_include 2
    _(list).wont_include 3
    _(nil).must_be_nil
    expect(1).wont_be_nil
    value("x").wont_equal "y"
    s = "a"
    _(s).must_be_same_as s
    _("a").wont_be_same_as "b"
  end

  it "checks types and predicates" do
    _(1).must_be_instance_of Integer
    _(1).must_be_kind_of Integer
    _(3).wont_be_instance_of String
    _(3).wont_be_kind_of String
    _(3).must_be :>, 2
    _(4).must_be :even?
    _(3).wont_be :even?
    _(1).wont_be :>, 2
    _(3).must_respond_to :even?
    _(3).wont_respond_to :nope
  end

  it "checks collections, numbers, patterns and paths" do
    _([]).must_be_empty
    _(list).wont_be_empty
    _(1.0).must_be_close_to 1.0001
    _(1.0).must_be_within_delta 1.00001
    _(100).must_be_within_epsilon 100.01
    _(1.0).wont_be_close_to 2.0
    _("abc").must_match(/b/)
    _("abc").wont_match(/z/)
    _("/").path_must_exist
    _("/no/such/path").path_wont_exist
  end

  it "checks raised errors" do
    e = _ { list.fetch(5) }.must_raise IndexError
    k = _ { { a: 1 }.fetch(:z) }.must_raise KeyError
    _(k.key).must_equal :z
    _(e.message).must_equal "index 5 outside of array bounds: -2...2"
  end
end

# A `before` block's ivars are the example's, not main's (decision 362's lowering leaves a receiverless DSL block alone).
describe "ivars set in before" do
  before do
    @spec_seen = [1, 2] #: Array[Integer]
  end

  it "reads them in the example" do
    _(@spec_seen).must_equal [1, 2]
  end
end

# An it block is its own frame for $_, as the method minitest defines from it is; a sent gets sets it (decision 459).
describe "last line" do
  before do
    @io = StringIO.new("one\ntwo\n")
    @name = :gets
  end

  it "reads $_ set by a gets sent by name" do
    @io.send(@name)
    _($_).must_equal "one\n"
    @io.readline
    _($_).must_equal "two\n"
  end
end

class SpecReopened
  def base = 1
end

# A class statement in a before block reopens the top-level class: describe is a block in MRI (decision 459).
describe "class in before" do
  before do
    class SpecReopened
      def extra = base + 1
    end
  end

  it "reopens the top-level class" do
    _(SpecReopened.new.extra).must_equal 2
  end
end

class SpecWeird
  attr_reader :n

  def initialize(n) = @n = n
  def ==(other) = n == other.n
end

# A describe's locals are one variable each, shared by its hooks, examples and nested describes (#162).
describe "locals of a describe" do
  a = b = nil
  log = []
  log << :start
  count = 1
  before do
    a = SpecWeird.new(0)
    b = SpecWeird.new(10)
    count += 1
  end

  it("compares") { _(a == b).must_equal false }

  it "counts across examples" do
    was = count
    count += 1
    _(count).must_equal was + 1
    _(count).must_be :>, 2
  end

  it("keeps an inner block's own") { [7].each { |count| _(count).must_equal 7 } }

  describe "nested" do
    a = SpecWeird.new(5)
    extra = 2
    log << :nested
    let(:sum) { b.n + extra }

    it("reads the outer one") { _([a.n, sum]).must_equal [0, 12] }
    it("ran where it is written") { _(log).must_equal %i[start nested end] }
  end

  log << :end
end

# A loop over elements known at compile time defines one example or describe per element (#162).
%w[b B].each { |f| describe("letter #{f}") { it("runs #{f}") { _(f.size).must_equal 1 } } }

describe "loops that define examples" do
  order = []
  [1, 2].each do |i|
    order << i
    order << (i * 10)
    it("ran in order #{i}") { _(order).must_equal [1, 10, 2, 20, 0] }
  end
  order << 0
  words = %w[x y]
  words.each { |w| it("word #{w}") { _(words).must_include w } }
  %i[upcase downcase].each { |m| it("sends #{m}") { _("aB".public_send(m).size).must_equal 2 } }
  2.times { |i| it("times #{i}") { _(i).must_be :<, 2 } }
  1.upto(2) { |i| describe("up to #{i}") { it("doubles") { _(i * 2).must_equal i + i } } }
  { "a" => 1, "b" => 2 }.each { |k, v| it("#{k} is #{v}") { _(k.ord - 96).must_equal v } }
  [[1, 2], [3, 6]].each { |x, y| it("doubles #{x}") { _(x * 2).must_equal y } }
  (1...3).each { |q| it("range #{q}") { _(q).must_be :<, 3 } }
  [[1, 2], [3]].each { |list| it { _(list.sum).must_equal 3 } }
  %w[p q].each_with_index do |z, i|
    doubled = z * 2
    [1, 2].each { |j| it("nested #{z}#{i}#{j}") { _((doubled * j).size).must_equal 2 * j } }
  end
end
