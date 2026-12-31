# rbs_inline: enabled

require "minitest/autorun"
require "stringio"

# Array#join, puts, flatten and File.join ask an object for to_str and to_ary, as MRI does (decision 420).
module ImplicitConvTests
  class Texty
    def to_str = "t"
    def to_s = "wrong"
  end

  class Listy
    def to_ary = [1, [2, Texty.new]]
    def to_s = "wrong"
  end

  class Plain
    def to_s = "plain"
  end

  class Hidden
    def to_s = "wrong"

    private

    def to_str = "hidden"
  end

  class Ghost
    def method_missing(name, *args) = name == :to_str ? "ghost" : super
    def to_s = "wrong"
  end

  class Denied
    def method_missing(name, *args) = name == :to_str ? "wrong" : super
    def respond_to_missing?(_name, _all = false) = false
    def to_s = "denied"
  end

  class Neither
    def to_str = nil
    def to_ary = nil
    def to_s = "neither"
  end

  class BadText
    def to_str = 5
  end

  class BadList
    def to_ary = 5
  end

  class Place
    def to_path = "/srv"
  end

  class Name < String
    def to_s = "wrong"
  end

  class ImplicitConvTest < Minitest::Test
    def test_join_order
      assert_equal "t", [Texty.new].join
      assert_equal "a-t-1", ["a", Texty.new, 1].join("-")
      assert_equal "1-2-t", [Listy.new].join("-")
      assert_equal "x,1,2,t,plain", ["x", Listy.new, Plain.new].join(",")
      assert_equal "neither", [Neither.new].join
      assert_equal "raw-1", [Name.new("raw"), 1].join("-")
    end

    def test_join_nested
      assert_equal "1.t.2.t..end", [1, [Texty.new, [2, Texty.new]], nil, :end].join(".")
      inner = [1, Texty.new]
      assert_equal "1 t 1 t", [inner, inner].join(" ")
    end

    def test_join_private_and_missing
      assert_equal "hidden", [Hidden.new].join
      assert_equal "ghost|denied", [Ghost.new, Denied.new].join("|")
    end

    def test_join_separator
      assert_equal "1t2t3", [1, [2, 3]].join(Texty.new)
    end

    def test_join_refuses_other_answers
      e = assert_raises(TypeError) { [BadText.new, 1].join }
      assert_match(/BadText#to_str gives Integer/, e.message)
      e = assert_raises(TypeError) { [BadList.new, 1].join }
      assert_match(/BadList#to_ary gives Integer/, e.message)
    end

    def test_join_recursive
      a = [1] #: Array[untyped]
      a << a
      assert_raises(ArgumentError) { a.join }
      b = [2] #: Array[untyped]
      c = [b] #: Array[untyped]
      b << c
      e = assert_raises(ArgumentError) { b.join("-") }
      assert_equal "recursive array join", e.message
    end

    def test_puts
      out = StringIO.new
      out.puts Listy.new, [Listy.new, nil], Plain.new, Neither.new
      assert_equal "1\n2\nt\n1\n2\nt\n\nplain\nneither\n".gsub("t\n", "wrong\n"), out.string
      shown, = capture_io { puts Listy.new, "x" }
      assert_equal "1\n2\nwrong\nx\n", shown
    end

    def test_flatten
      list = [0, Listy.new].flatten
      assert_equal [0, 1, 2], list[0, 3]
      assert_equal 4, list.size
      assert_equal 3, [0, Listy.new].flatten(1).size
    end

    def test_file_join
      parts = [Texty.new, "a"]
      assert_equal "t/a", File.join(*parts)
      assert_equal "a/t", File.join("a", parts[0])
      where = [Place.new, "a"]
      assert_equal "/srv/a", File.join(*where)
    end

    def test_nil_compared
      assert_equal 0, (nil <=> nil)
      assert_nil (nil <=> 1)
    end
  end
end
