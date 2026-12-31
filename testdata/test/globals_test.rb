require "minitest/autorun"
require "English"
require "stringio"

$globals_count = 0
$globals_names = [] #: Array[String]
$globals_label = nil #: String?
$globals_left, $globals_right = 1, "r"
$globals_first = nil #: Integer?
$globals_rest = nil #: Array[Integer]?

$globals_or ||= {}
$globals_or[:a] = 1 #: untyped
$globals_or ||= { b: 2 }
$globals_or_count ||= 5
$globals_or_count += 1
$globals_or_count ||= 9
$globals_or_zero ||= 0
$globals_or_flag ||= false
$globals_or_flag ||= true
def globals_or_late = $globals_or_late ||= 8
$globals_or_late = 2

def globals_bump(n)
  $globals_count += n
  $globals_names << "b#{n}"
end

# never called: a literal past 64 bits compiles, raising only when run (decision 361)
def globals_big = 0x1_0000_0000_0000_0000

module GlobalsTests
  class Opts
    def pick(cls = nil, msg = nil)
      return "none" if msg.nil?

      msg.is_a?(Regexp) ? "re" : "#{cls}:#{msg}"
    end
  end

  class GlobalsTest < Minitest::Test
    def three = [1, 2, 3]

    def test_multiple_assignment
      assert_equal [1, "r"], [$globals_left, $globals_right]
      $globals_left, $globals_right = 5, $globals_right + "!"
      assert_equal [5, "r!"], [$globals_left, $globals_right]
      $globals_first, *$globals_rest = three
      assert_equal [1, [2, 3]], [$globals_first, $globals_rest]
    end

    def test_program_globals
      globals_bump(2)
      globals_bump(3)
      assert_equal 5, $globals_count
      assert_equal %w[b2 b3], $globals_names
      $globals_label ||= "first"
      $globals_label ||= "second"
      assert_equal "first", $globals_label
      $globals_flag = true
      $globals_flag &&= $globals_count > 9
      assert_equal false, $globals_flag
    end

    # `||=` as a global's first write assigns it: unset reads as nil (#293).
    def test_or_write_is_the_first_write
      assert_equal [6, 0, true], [$globals_or_count, $globals_or_zero, $globals_or_flag]
      assert_equal 1, $globals_or[:a]
      assert_nil $globals_or[:b]
      assert_equal 2, globals_or_late
    end

    def test_only_nil_local
      x = nil
      assert_nil x
      assert_equal "nil", x.inspect
      assert_equal [], x.to_a
      r = (1 if x)
      assert_nil r
    end

    def test_param_typed_only_by_nil_default
      assert_equal "none", Opts.new.pick
    end
  end
end

# English's names and the separators they alias (decision 415): $; for split, $, for join, $\\ after print.
module GlobalsTests
  class EnglishTest < Minitest::Test
    def test_match_references
      "hello world" =~ /o (w)(x)?/
      assert_equal(["o w", "hell", "orld", "w"], [$MATCH, $PREMATCH, $POSTMATCH, $LAST_PAREN_MATCH])
      assert_equal([$`, $'], [$PREMATCH, $POSTMATCH])
    end

    def test_error_info_and_position
      begin
        raise "boom"
      rescue
        assert_equal("boom", $ERROR_INFO.message)
        assert($ERROR_POSITION.is_a?(Array))
      end
      assert_nil($ERROR_INFO)
      assert((1 / 0 rescue $ERROR_POSITION).is_a?(Array))
    end

    def test_streams_and_argv
      assert($DEFAULT_OUTPUT == $stdout)
      assert($ARGV == ARGV)
    end

    def test_field_separator_splits
      $; = ","
      assert_equal(["x", "y z"], "x,y z".split)
      assert_equal(",", $FS)
    ensure
      $; = nil
    end

    def test_separators_in_multiple_assignment
      saved_rs, $/ = $/, "cd"
      saved_fs, $; = $;, ","
      assert_equal(["ab", ["x", "y z"]], ["abcd".chomp, "x,y z".split])
    ensure
      $/, $; = saved_rs, saved_fs
    end

    def test_output_field_separator_joins
      $, = "-"
      assert_equal("1-2", [1, 2].join)
      assert_equal("1+2", [1, 2].join("+"))
      assert_equal("-", $OFS)
    ensure
      $, = nil
    end

    def test_print_separators
      out = StringIO.new
      $, = ","
      $\ = "!"
      out.print("a", "b")
      assert_equal("a,b!", out.string)
      assert_equal("!", $ORS)
    ensure
      $, = nil
      $\ = nil
    end
  end
end

module GlobalsTests
  # A send in a frame that keeps $_ still has its own value (decision 459).
  class SentInLastLineFrameTest < Minitest::Test
    def test_a_literal_name
      $_ = "line"
      x = "a".send(:upcase)
      y = "b".public_send("center", 5, "-")
      z = [3, 1].__send__(:sort).first
      assert_equal ["A", "--b--", 1, "line"], [x, y, z, $_]
    end

    def test_a_literal_gets
      io = StringIO.new("q\nr\n")
      a = io.send(:gets)
      assert_equal ["q\n", "q\n"], [a, $_]
      io.send(:readline)
      assert_equal "r\n", $_
    end

    def test_every_write_form
      $_ ||= "x"
      a = $_
      $_ += "y"
      $_ &&= "#{$_}z"
      [1].each { $_ += "!" }
      b = $_
      $_, c = "p", "q"
      $, = $_
      d = $,
      $, = nil
      assert_equal ["x", "xyz!", "p", "q", "p"], [a, b, $_, c, d]
    end

    def sent(m, io)
      $_ = "old"
      v = io.send(m)
      w = [1].map { io.send(m) }
      [v, w, $_]
    end

    def test_a_computed_name
      assert_equal ["a\nb\n", [""], "old"], sent(:read, StringIO.new("a\nb\n"))
      assert_equal ["a\n", ["b\n"], "b\n"], sent(:gets, StringIO.new("a\nb\n"))
    end
  end
end
