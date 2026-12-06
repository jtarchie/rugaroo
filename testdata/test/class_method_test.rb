# rbs_inline: enabled

require "minitest/autorun"

module ClassMethodTests
  # ActiveRecord's shape: Base's class methods build through hooks each model overrides.
  class Model
    #: (Integer) -> instance
    def self.find(id) = _find(id)

    #: (Integer) -> Model
    def self._find(id) = Model.new

    #: () -> Array[Model]
    def self._all = []

    #: () -> String
    def kind = "model"
  end

  class Post < Model
    #: (Integer) -> Post
    def self._find(id) = Post.new

    #: () -> Array[Post]
    def self._all = [Post.new, Post.new]

    #: () -> String
    def kind = "post"

    #: () -> String
    def title = "hello"
  end

  #: (Hash[String, untyped]) -> Hash[String, untyped]
  def self.copy(h)
    out = {} #: Hash[String, untyped]
    h.each do |k, v|
      if v.is_a?(Hash)
        out[k] = ClassMethodTests.copy(v)
      else
        out[k] = v
      end
    end
    out
  end

  #: (Hash[String, String]) -> Hash[String, String]
  def self.copy_strings(h)
    out = {} #: Hash[String, String]
    h.each do |k, v|
      if v.is_a?(Integer)
        out[k] = (v + 1).to_s
      else
        out[k] = v
      end
    end
    out
  end

  # Sqlx's shape: the finders arrive by `extend`, so `instance` is the extending class at each call.
  module Finder
    #: (Integer id) -> instance
    def find(id) = new(id)

    #: (Integer id) -> instance?
    def find_by(id) = id.positive? ? new(id) : nil

    #: (Integer n) -> Array[instance]
    def first_n(n) = (1..n).map { |i| new(i) }

    #: (Integer n) { (instance) -> void } -> void
    def each_row(n)
      first_n(n).each { |row| yield row }
    end
  end

  class Row
    extend Finder

    attr_reader :id #: Integer

    #: (Integer id) -> void
    def initialize(id)
      @id = id
    end
  end

  class Article < Row
    #: () -> String
    def title = "article #{id}"

    #: () -> Array[String]
    def self.titles = first_n(2).map { |article| article.title }
  end

  class Draft < Article
    #: (Integer id) -> Draft
    def self.find(id) = new(id * 100)
  end

  #: (Article) -> String
  def self.article_title(article) = article.title

  class SingletonQProbe; end
  module SingletonQMod; end

  class SingletonQTest < Minitest::Test
    def test_singleton_class_query_on_class_objects
      assert_equal false, SingletonQProbe.singleton_class?
      assert_equal false, SingletonQMod.singleton_class?
      k = SingletonQProbe
      k = nil if ARGV.size > 99 # a singleton(C)? local, as in #216
      assert_equal false, k.singleton_class?
      assert_equal 5, k.class_eval { 5 }
    end
  end

  class InstanceTest < Minitest::Test
    def test_instance_is_the_receivers_class
      assert_equal "hello", Post.find(1).title
      assert_equal "model", Model.find(1).kind
    end

    def test_instance_from_an_extended_module
      assert_equal "article 1", ClassMethodTests.article_title(Article.find(1))
      assert_equal "article 2", Article.find_by(2)&.title
      assert_nil Article.find_by(0)
      assert_equal 3, Row.find(3).id
    end

    def test_instance_inside_a_container
      assert_equal ["article 1", "article 2"], Article.first_n(2).map { |article| article.title }
      assert_equal [1], Row.first_n(1).map { |row| row.id }
      seen = [] #: Array[String]
      Article.each_row(2) { |article| seen << article.title }
      assert_equal ["article 1", "article 2"], seen
      assert_equal ["article 1", "article 2"], Article.titles
    end

    def test_instance_with_an_override_below
      assert_equal "article 100", Draft.find(1).title
      assert_equal "article 1", Draft.first_n(1).first&.title
      klass = [Article, Draft].last
      assert_equal 200, klass&.find(2)&.id
    end

    def test_a_wider_array_result_override
      assert_equal 2, Post._all.length
      assert_equal %w[post post], Post._all.map(&:kind)
    end

    def test_an_impossible_is_a_branch
      assert_equal({ "a" => "1" }, ClassMethodTests.copy_strings({ "a" => "1" }))
      assert_equal({ "a" => { "b" => 1 } }, ClassMethodTests.copy({ "a" => { "b" => 1 } }))
    end
  end

  # A receiverless Kernel call in a class method is Kernel's unless the running class defines the name (decision NNN).
  class KernelBase
    def self.go = rand(1)
    def self.fmt = format("%d", 1)
    def self.int = Integer("3")
    def self.arr = Array(nil)
  end

  class KernelSub < KernelBase
    def self.rand(_n) = :sub
    def self.format(*) = :sub
    def self.Integer(*) = :sub
    def self.Array(*) = :sub
    def self.puts(*) = :sub
  end

  class KernelDeep < KernelSub; end

  class KernelShadowTest < Minitest::Test
    def test_the_base_class_runs_kernels_function
      assert_equal 0, KernelBase.go
      assert_equal "1", KernelBase.fmt
      assert_equal 3, KernelBase.int
      assert_equal [], KernelBase.arr
    end

    def test_the_subclass_runs_its_own
      assert_equal :sub, KernelSub.go
      assert_equal :sub, KernelSub.fmt
      assert_equal :sub, KernelSub.int
      assert_equal :sub, KernelSub.arr
    end

    def test_a_deeper_class_takes_the_nearest_override
      assert_equal :sub, KernelDeep.go
      assert_equal :sub, KernelDeep.fmt
    end

    def test_the_overrides_called_directly
      assert_equal :sub, KernelSub.rand(1)
      assert_equal :sub, KernelSub.Integer("3")
      assert_equal :sub, KernelSub.puts(1)
    end
  end
end
