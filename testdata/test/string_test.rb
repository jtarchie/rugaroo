# rbs_inline: enabled

require "minitest/autorun"
require "English"
require "stringio"
require "digest"
require "securerandom"
require "zlib"

# A format held in a variable reaches the runtime directive parser, not the compile-time lowering of a literal (decision 377).
#: (String, untyped) -> String
def string_fmt_dyn(f, a)
  format(f, a)
end

# Helpers for the checks that were testdata/run/string_split.rb.
#: (String) -> Integer
def vowels(s)
  s.each_char { |c| return 1 if "aeiou".include?(c) }
  0
end

# Helpers for the checks that were testdata/run/string_symbol.rb.
#: (Hash[Symbol, String]) -> String
def string_greet(opts) = "hi #{opts[:name]}"

# Helpers for the checks that were testdata/run/string_dynamic.rb.
#: (untyped) -> untyped
def string_ident(v) = v

# replace and clear on a String the method appends to: the caller's String takes them (decision 455)
def string_refill(buf)
  buf << "a"
  buf.replace("z")
  buf << "q"
  nil
end

# An out parameter passed on to a callee whose other parameter is a mixed-value Hash (decision 447 types it): #128's
# untyped-callee case, which compiles now
def string_mixed_inner(buf, h)
  buf << h[:a].to_s
  nil
end

def string_mixed_outer(buf, items)
  buf << "["
  items.each { |h| string_mixed_inner(buf, h) }
  nil
end

#: (Object) -> String
def string_kind(o) = o.class.name

#: (Object) -> String
def desc(o) = "#{o}|#{o.inspect}|#{o.is_a?(String)}|#{o.is_a?(Symbol)}"

#: (untyped) -> untyped
def string_ident_class(v) = v

#: (untyped) -> untyped
def string_ident_cmp(v) = v

# Helpers for the checks that were testdata/run/string_nil_receiver.rb.
#: (String?) -> String
def string_label(v)
  return "none" unless v

  v.capitalize
end

#: () -> String
def string_bin_lm_gsub
  y = "é".b
  out = y.gsub(/./) { |m| "#{m.ord}," }
  $~ ? out : ""
end

#: () -> Integer?
def string_bin_lm_index
  v = "éa".b
  r = v =~ /a/
  $~ ? r : nil
end

#: (String) -> Integer
def string_bin_split(x) = x.split(//n).size

#: () -> [Integer?, Integer?]
def string_bin_lm_offsets
  v = "éa".b
  v =~ /a/
  [$~&.begin(0), $~&.end(0)]
end

# Unannotated: inference types buf, and outer is an out parameter only through inner (#128).
def string_out_inner(buf, i)
  buf << i.to_s
  nil
end

def string_out_outer(buf, items)
  items.each { |it| string_out_inner(buf, it) }
  nil
end

module StringTests
  # Helpers for the checks that were testdata/run/string_literals.rb.
  class Pt
    attr_reader :x #: Integer

    #: (Integer) -> void
    def initialize(x)
      @x = x
    end

    #: () -> String
    def to_s = "Pt(#{x})"
  end

  # Helpers for the checks that were testdata/run/string_mid.rb.
  # default inspect stays distinct from a user to_s
  class MidPt
    attr_reader :x #: Integer

    #: (Integer) -> void
    def initialize(x)
      @x = x
    end

    #: () -> String
    def to_s = "MidPt(#{x})"
  end

  # a module's #{self} and bare to_s/inspect dispatch to the includer
  module Tagged
    #: () -> String
    def tag = "[#{self}]"

    #: () -> String
    def loud = to_s.upcase

    #: () -> String
    def shown = "<#{inspect}>"
  end

  class Item
    include Tagged

    #: () -> String
    def to_s = "item"

    #: () -> String
    def inspect = "#<Item>"
  end

  # Helpers for the checks that were testdata/run/string_bugs.rb.
  # Kernel#to_s/inspect show a heap address
  class Foo
  end

  # a literal passed to a generic param keeps String
  class Fmt
    # @rbs [T] (T) -> String
    def show(x) = "<#{x}>|#{x.inspect}"
  end

  # a String subclass held untyped into a `String | Integer` slot is its String (Homebrew's Cask::DSL::Version)
  class VerTag < String
  end

  class StringSubclassUnionTest < Minitest::Test
    #: (String | Integer) -> String
    def kind(x) = x.is_a?(String) ? "s:#{x}" : "i"

    def test_subclass_into_union
      v = VerTag.new("1.0") #: untyped
      assert_equal ["s:1.0", "i"], [kind(v), kind(3)]
    end
  end

  class StringConvertTest < Minitest::Test
    # to_i reads an optional sign and leading digits after whitespace; anything else is 0.
    def test_to_i_reads_an_optional
      assert_equal 42, "42abc".to_i
      assert_equal 42, " 42".to_i
      assert_equal -7, "-7".to_i
      assert_equal 5, "+5".to_i
      assert_equal 0, "abc".to_i
      assert_equal 0, "".to_i
      assert_equal 12, "12e3".to_i
      assert_equal 0, "0x1A".to_i
      assert_equal 9, "\n 9 \n".to_i
      assert_equal 0, "- 4".to_i
      assert_equal 0, "--4".to_i
      assert_equal 7, "007".to_i
      assert_equal 0, "-0".to_i
      assert_equal 3, "3.9".to_i
      assert_equal 9223372036854775807, "9223372036854775807".to_i
      assert_equal -9223372036854775808, "-9223372036854775808".to_i
      assert_equal 43, ("42".to_i + 1)
      assert_equal 12, "12 34".to_i
    end

    # to_f on well-formed input, including exponents and leading dots.
    def test_to_f_on_well_formed
      assert_equal 3.5, "3.5".to_f
      assert_equal 0.0, "abc".to_f
      assert_equal 1000.0, "1e3".to_f
      assert_equal 0.5, ".5".to_f
      assert_equal 2.25, "  2.25  ".to_f
      assert_equal -0.0, "-0.0".to_f
      assert_equal 0.0, "0x1A".to_f
      assert_equal 0.0, "".to_f
      assert_equal 1.0, "1.".to_f
      assert_equal -0.0015, "-1.5e-3".to_f
      assert_equal 10.0, "10".to_f
      assert_equal 1000.5, "1_000.5".to_f
      assert_equal 0.30000000000000004, ("0.1".to_f + "0.2".to_f)
    end

    # ord is the first character's codepoint.
    def test_ord_is_the_first_character
      assert_equal 97, "a".ord
      assert_equal 233, "é".ord
      assert_equal 128512, "😀".ord
      assert_equal 97, "abc".ord
      assert_equal 10, "\n".ord
    end

    # to_sym round-trips through Symbol.
    def test_to_sym_round_trips_through
      assert_equal :str, "str".to_sym
      assert_equal :"with space", "with space".to_sym
      assert_equal :"", "".to_sym
      assert_equal :a?, "a?".to_sym
      assert_equal true, ("x".to_sym == :x)
      assert_equal :abc, :abc.to_s.to_sym
    end

    # inspect escapes quotes, backslashes, named control chars and #{ #$ #@.
    def test_inspect_escapes_quotes_backslashes_named
      assert_equal "\"tab\\there\"", "tab\there".inspect
      assert_equal "\"quote\\\"d\"", "quote\"d".inspect
      assert_equal "\"new\\nline\"", "new\nline".inspect
      assert_equal "\"back\\\\slash\"", "back\\slash".inspect
      assert_equal "\"\\a\\b\\v\\f\\r\\e\"", "\a\b\v\f\r\e".inspect
      assert_equal "\"'single'\"", "'single'".inspect
      assert_equal "\"\"", "".inspect
      assert_equal "\"\\\#{x} \\\#$y \\\#@z #x # #\"", "\#{x} \#$y \#@z #x # #".inspect
      assert_equal "\"é日本😀\"", "é日本😀".inspect
      assert_equal "\" x\"", "\u00a0x".inspect
      assert_equal "\"​\"", "\u200b".inspect
      assert_equal 11, "a\\b\"c'd".inspect.size
      assert_equal 4, "\n".inspect.size
      assert_equal "[\"a\\tb\", \"c\\\"d\"]", ["a\tb", "c\"d"].inspect
    end

    # inspect output is itself a valid literal that reads back the same.
    def test_inspect_output_is_itself_a
      src = "x\ty\n\"z\""
      assert_equal "\"x\\ty\\n\\\"z\\\"\"", src.inspect
      assert_equal true, ("x\ty\n\"z\"" == src)
    end
  end

  class StringLiteralsTest < Minitest::Test
    # Single quotes keep #{} and \n literally; only \' and \\ are escapes.
    def test_single_quotes_keep_and_n
      assert_equal "single \#{not} \\n raw", 'single #{not} \n raw'
      assert_equal "'q' \\ \\n", '\'q\' \\ \n'
      assert_equal "", ''
    end

    # Double-quoted escapes, including \u{} with several codepoints and octal/hex.
    def test_double_quoted_escapes_including_u
      assert_equal "tab\tnl\\n", "tab\tnl\\n"
      assert_equal "é😀A\e |", "é\u{1F600}\x41\e\s|"
      assert_equal "AAB", "\101\u{41 42}"
      assert_equal 1, "\0".size
      assert_equal 1, "\cA".ord
    end

    # Percent literals with every delimiter pair, nesting included.
    def test_percent_literals_with_every_delimiter
      assert_equal "paren (nested) 'q'", %q(paren (nested) 'q')
      assert_equal "brack 3", %Q[brack #{1 + 2}]
      assert_equal "par (x)", %(par (x))
      assert_equal "ang", %<ang>
      assert_equal "bar", %|bar|
      assert_equal "br {n} 1", %Q{br {n} #{1}}
      assert_equal ["a", "b", "c"], %w[a b c]
      assert_equal [:a, :b, :c], %i[a b c]
      assert_equal [], %w[]
    end

    # Character literals are one-character strings.
    def test_character_literals_are_one_character
      assert_equal "a", ?a
      assert_equal "\n", ?\n
      assert_equal "é", ?é
      assert_equal " ", ?\s
      assert_equal "\t", ?\t
      assert_equal "ab", (?a + ?b)
      assert_equal "a)b", %q(a\)b)
      assert_equal 1, "\C-a".ord
      assert_equal 1, "\c?".bytesize
    end

    # Adjacent plain literals and backslash-newline continue one string.
    def test_adjacent_plain_literals_and_backslash
      assert_equal "adjacentlits", "adj" "acent" 'lits'
      assert_equal "line one continued", "line one \
continued"
    end

    # Heredocs: squiggly strips indentation, dash keeps it, quoted is raw.
    def test_heredocs_squiggly_strips_indentation_dash
      n = 5
      s = "str"
      h = <<~EOS
  indented #{n}
    more
  done
      EOS
      assert_equal "indented 5\n  more\ndone\n", h
      r = <<~'RAW'
  raw #{n} \t
      RAW
      assert_equal "raw \#{n} \\t\n", r
      d = <<-DASH
    keep #{s}
      DASH
      assert_equal "    keep str\n", d
      assert_equal "SHOUT IT", <<~EOS.strip.upcase
  shout #{"it"}
      EOS
    end

    # Squiggly dedent skips blank lines, counts a tab, and keeps an interpolated value's own spaces.
    def test_squiggly_dedent_skips_blank_lines
      val = "  val"
      dedent = <<~EOS

  a

    b
	tab
    #{val}
      EOS
      assert_equal "\na\n\n  b\n\ttab\n    val\n", dedent
      m = <<~EOS
  x #{[1, 2].map { |i|
    i * 2
  }.join(",")} y
      EOS
      assert_equal "x 2,4 y\n", m
      a, b = <<~A, <<~B
  first
      A
  second
      B
      assert_equal "first\n", a
      assert_equal "second\n", b
    end

    # Interpolation calls to_s on each type; nil (typed or optional) is empty.
    def test_interpolation_calls_to_s_on
      n = 5
      s = "str"
      f = 2.5
      sym = :sy
      nl = nil #: Integer?
      some = 7 #: Integer?
      t = true
      arr = [1, 2] #: Array[Integer]
      assert_equal "5 2.5 str sy [] [7] true [1, 2]  false", "#{n} #{f} #{s} #{sym} [#{nl}] [#{some}] #{t} #{arr} #{nil} #{false}"
      assert_equal "Pt(3) and big", "#{Pt.new(3)} and #{n > 3 ? "big" : "small"}"
      assert_equal "nested inner 6", "nested #{"inner #{n + 1}"}"
      assert_equal "1", "#{"#{"#{1}"}"}"
      assert_equal "STR3", "#{s.upcase}#{s.size}"
      assert_equal "[2, 4]", "#{[1, 2].map { |x| x * 2 }}"
      assert_equal "pos", "#{if n > 0 then "pos" else "neg" end}"
      assert_equal "few", "#{case n when 1 then "one" when 4, 5 then "few" else "many" end}"
      assert_equal ["a5", "b", "strc"], %W[a#{n} b #{s}c]
      assert_equal 1, %W[#{n}].size
      maybe = "abc"[5]
      assert_equal "maybe=[] [b]", "maybe=[#{maybe}] [#{"abc"[1]}]"
      assert_equal "-0.0 1.0e+20 1.0e-05 100.0 0.3333333333333333 4611686018427387904 -5", "#{-0.0} #{1e20} #{1.0e-5} #{100.0} #{1.0 / 3} #{2**62} #{-5}"
      assert_equal "sym=a b arr=[:a, \"b\", 1.5, nil] h={\"k\" => :v} hs={a: 1}", "sym=#{:"a b"} arr=#{[:a, "b", 1.5, nil]} h=#{{ "k" => :v }} hs=#{{ a: 1 }}"
      u = 1 #: untyped
      assert_equal "u=1", "u=#{u}"
      assert_equal "cls=String tup=[1, \"a\"] tri=[1, \"a\", :b]", "cls=#{String} tup=#{[1, "a"]} tri=#{[1, "a", :b]}"
      assert_equal "only str", "only #{s}"
      assert_equal "str", "#{s}"
      assert_equal "strstr", "#{s}#{s}"
      assert_equal "5", "#{n}"
    end

    # Interpolation builds a fresh String each time.
    def test_interpolation_builds_a_fresh_string
      parts = [] #: Array[String]
      3.times { |i| parts << "p#{i}" }
      assert_equal ["p0", "p1", "p2"], parts
      assert_equal true, "a#{1}b" == "a1b"
    end
  end

  class StringMidTest < Minitest::Test
    def test_section_0
      assert_equal false, (MidPt.new(3).inspect == MidPt.new(3).to_s)
      assert_equal true, MidPt.new(3).inspect.include?("@x=3")
      assert_equal "[item]", Item.new.tag
      assert_equal "ITEM", Item.new.loud
      assert_equal "<#<Item>>", Item.new.shown
      assert_equal "abxyxyx", "ab".ljust(7, "xy")
      assert_equal "-=-=ab", "ab".rjust(6, "-=")
      assert_equal "*+*ab*+*+", "ab".center(9, "*+")
      assert_equal "éüü", "é".ljust(3, "ü")
      assert_equal "he wrd", "hello world".delete("lo")
      assert_equal "llo", "hello".delete("a-k")
      assert_equal "ll", "hello".delete("^l")
      e = assert_raises(ArgumentError) { "x".ljust(3, "") }
      assert_equal "zero width padding", e.message
      assert_equal "03.14|ab  |ff|FF|10|101|0xff|0b101|+3| 3|1.234568e+04|1.200000E-04|1.23457e+06|100000|0.0001|A|h|%|nil|sym", format("%05.2f|%-4s|%x|%X|%o|%b|%#x|%#b|%+d|% d|%e|%E|%g|%g|%g|%c|%c|%%|%p|%s", 3.14159, "ab", 255, 255, 8, 5, 255, 5, 3, 3, 12345.678, 0.00012, 1234567.0, 100000.0, 0.0001, 65, "hey", nil, :sym)
      assert_equal "hi        |     there|ab| 99.5%", format("%-10s|%10s|%.2s|%5.1f%%", "hi", "there", "abc", 99.5)
      assert_equal "x and 002.2", format("%<a>s and %<b>05.1f", a: "x", b: 2.25)
      assert_equal "1-", format("%{a}-%{b}", a: 1, b: nil)
      assert_equal "    1|2   |", format("%*d|%-*d|", 5, 1, 4, 2)
      assert_equal "3", format("%d", 3.99)
      assert_equal "26", format("%d", "0x1A") # a String argument follows Kernel#Integer's rules
      assert_equal "1000.5", format("%.1f", "1_000.5")
      e = assert_raises(ArgumentError) { format("%d", "1__2") }
      assert_equal "invalid value for Integer(): \"1__2\"", e.message
      assert_equal "-3", format("%d", -3.5)
      assert_equal "1.000000", format("%f", 1)
      assert_equal "0 2 2", format("%.0f %.0f %.0f", 0.5, 1.5, 2.5)
      assert_equal "[1, \"a\"]", format("%s", [1, "a"])
      assert_equal " -5|-5 |-05", format("%3d|%-3d|%03d", -5, -5, -5)
      assert_equal "3.14|    3.1416|1.23e+03  |", format("%.3g|%10.4f|%-10.2e|", 3.14159, Math::PI, 1234.5)
      assert_equal "Inf -Inf NaN", format("%f %f %e", Float::INFINITY, -Float::INFINITY, Float::NAN)
      assert_equal "1010 31", format("%B %d", 10, "0x1f")
      assert_equal "-003.142", sprintf("%08.3f", -3.14159)
      assert_equal "x and nil", "%s and %p" % ["x", nil]
      assert_equal "00042", "%05d" % 42
      assert_equal "12.3%", "%.1f%%" % 12.34
      assert_equal "ab   |", "%-5s|" % :ab
      e = assert_raises(ArgumentError) { format("%d %d", 1) }
      assert_equal "too few arguments", e.message
      e = assert_raises(ArgumentError) { format("%d", "abc") }
      assert_equal "invalid value for Integer(): \"abc\"", e.message
      ke = assert_raises(KeyError) { format("%<x>s", y: 1) }
      assert_equal "key<x> not found", ke.message
      assert_equal 5, "0b101".to_i(0)
      assert_equal 255, "ff".to_i(16)
      assert_equal 35, "z".to_i(36)
      assert_equal 12, "12abc".to_i(10)
      assert_equal 255, "ff".hex
      assert_equal -26, "-0x1A".hex
      assert_equal 511, "777".oct
      assert_equal 3, "0b11".oct
      assert_equal 0, "junk".hex
      assert_equal 9223372036854775807, "7fffffffffffffff".hex
      assert_equal -9223372036854775807, "-7fffffffffffffff".hex
      assert_equal 9223372036854775807, "777777777777777777777".oct
      assert_equal "ba", "az".succ
      assert_equal "aaa", "zz".succ
      assert_equal "b0", "a9".succ
      assert_equal "AAa", "Zz".succ
      assert_equal "2.0", "1.9".next
      assert_equal "", "".succ
      assert_equal "1z0z9", "1_0a9".tr('\\\\-a-z', "z") # an escaped start can open a range (found by TestFuzzDiff)
      assert_equal "9999\n9", "AzAz\n-".tr('\\--\\-^\\é日z', "0-9") # a range end is read raw
      assert_equal "Z", "Z".tr("\\-", "A-Zzz日-\\") # the to-list is read only as far as the from-list needs
      assert_equal "", "".delete("x-b") # tr and delete do not read the lists of an empty string
      assert_raises(ArgumentError) { "".count("x-b") } # count and squeeze do
      assert_equal "_-_AA", "_-_Z".succ # the carry stops at a gap between a letter and a digit (found by TestFuzzDiff)
      assert_equal "b0b1\nAA", "b0b1\nZ".succ
      assert_equal "2.0.0", "1.9.9".succ
      assert_equal 5, "hello world".count("lo")
      assert_equal 5, "hello".count("a-y")
      assert_equal 3, "hello".count("^l")
      assert_equal "abc", "aaabbbccc".squeeze
      assert_equal "abbbccc", "aaabbbccc".squeeze("a")
      assert_equal "misisipi", "mississippi".squeeze("sp")
      assert_equal "hELLO wORLD", "Hello World".swapcase
      assert_equal -1, "abc".casecmp("ABD")
      assert_equal true, "abc".casecmp?("ABC")
      assert_equal false, "abc".casecmp?("abd")
      assert_equal true, "hello".start_with?("x", "he")
      assert_equal [true, false, true], ["  include x".start_with?(/\s*include\s+/), "xinclude a".start_with?(/include/), "abc".start_with?(/b|a/)]
      assert_equal true, "hello".end_with?("x", "lo")
      assert_equal "llo", "hello".delete_prefix("he")
      assert_equal "hel", "hello".delete_suffix("lo")
      assert_equal "hello", "hello".delete_prefix("x")
      assert_equal ["key", "=", "value=x"], "key=value=x".partition("=")
      assert_equal ["key=value", "=", "x"], "key=value=x".rpartition("=")
      assert_equal ["abc", "", ""], "abc".partition("z")
      assert_equal ["", "", "abc"], "abc".rpartition("z")
      assert_equal "ab", "abc".chop
      assert_equal "a", "a\r\n".chop
      assert_equal "a", "abc".chr
      assert_equal "", "".chr
      assert_equal false, "héllo".ascii_only?
      assert_equal true, "hello".ascii_only?
      assert_equal ["a", "b,c,d"], "a,b,c,d".split(",", 2)
      assert_equal ["a", "b  c"], "a b  c".split(" ", 2)
      assert_equal ["a", "b", "", ""], "a,b,,".split(",", -1)
      assert_equal ["a", "b", "c"], "abc".each_char.to_a
      assert_equal ["a\n", "b\n"], "a\nb\n".each_line.to_a
      each_lines = [] #: Array[String]
      "x\ny".each_line { |l| each_lines << l }
      assert_equal ["x\n", "y"], each_lines
      assert_equal "ello", "hello"[1..]
      assert_equal "ell", "hello".slice(1, 3)
      assert_equal "ababab", "ab" * 3
      assert_equal "STRASSE", "Straße".upcase
      assert_equal "àéî", "ÀÉÎ".downcase
      assert_equal "Hello world", "hello world".capitalize
      assert_equal "Hello", "HELLO".capitalize
      assert_equal "003.1", "%05.1f" % 3.14159
      assert_equal "ABC", "abc".tr("a-c", "A-C")
      assert_equal 294, "abc".bytes.sum
    end
  end

  class StringSplitTest < Minitest::Test
    # chars and each_char walk characters, not bytes.
    def test_chars_and_each_char_walk
      assert_equal ["h", "é", "y", "😀"], "héy😀".chars
      assert_equal [], "".chars
      assert_equal 2, "ab".chars.size
      out = [] #: Array[String]
      "añb".each_char { |c| out << c.upcase }
      assert_equal ["A", "Ñ", "B"], out
    end

    # grapheme_clusters follows UAX #29 extended clusters (decision 563).
    def test_grapheme_clusters
      assert_equal ["c", "d"], [1, "cd"][1].grapheme_clusters
      assert_equal ["é", "x"], "éx".grapheme_clusters
      assert_equal ["a", "\r\n", "b"], "a\r\nb".grapheme_clusters
      assert_equal 1, "\u{1F468}‍\u{1F469}‍\u{1F467}".grapheme_clusters.size
      assert_equal ["‼‍‍", "®"], "‼‍‍®".grapheme_clusters
      assert_equal ["‼‍́‍", "®"], "‼‍́‍®".grapheme_clusters
      assert_equal ["\u{1F1EF}\u{1F1F5}", "\u{1F1FA}"], "\u{1F1EF}\u{1F1F5}\u{1F1FA}".grapheme_clusters
      assert_equal 1, "각".grapheme_clusters.size
      assert_equal 1, "क्ष".grapheme_clusters.size
      assert_equal ["a", "\xFF", "b"], "a\xffb".grapheme_clusters
      assert_equal [], "".grapheme_clusters
    end

    def test_each_grapheme_cluster
      out = [] #: Array[String]
      "aéb".each_grapheme_cluster { |g| out << g }
      assert_equal ["a", "é", "b"], out
      assert_equal 2, "ab".each_grapheme_cluster.size
    end

    # each_char is an iterator: break and next are plain loop control.
    def test_each_char_is_an_iterator
      n = 0
      "stop here".each_char do |c|
        break if c == " "
        next if c == "o"

        n += 1
      end
      assert_equal 3, n
      assert_equal 0, vowels("xyz")
      assert_equal 1, vowels("xa")
    end

    # lines keeps the separator and never yields a trailing empty line.
    def test_lines_keeps_the_separator_and
      assert_equal ["a\n", "b\n"], "a\nb\n".lines
      assert_equal ["a\n", "b"], "a\nb".lines
      assert_equal [], "".lines
      assert_equal ["\n", "\n"], "\n\n".lines
      assert_equal ["a\r\n", "b"], "a\r\nb".lines
      assert_equal ["no newline"], "no newline".lines
      assert_equal 3, "x\n\ny".lines.size
    end

    # lines(chomp: true) drops "\n" and "\r\n"; a last line without "\n" keeps a lone "\r".
    def test_lines_chomp
      assert_equal ["a", "b", "", "c\r"], "a\nb\r\n\nc\r".lines(chomp: true)
      assert_equal ["a", "b"], "a\nb\n".lines(chomp: true)
      assert_equal [], "".lines(chomp: true)
      assert_equal ["a\n"], "a\n".lines(chomp: false)
    end

    def test_lines_separator
      assert_equal [["ax", "bx", "x", "c"], ["a", "b", "", "c"]], ["axbxxc".lines("x"), "axbxxc".lines("x", chomp: true)]
      assert_equal [["a\n\n", "b\nc\n\n"], ["a", "b\nc"]], ["a\n\n\nb\nc\n\n".lines(""), "a\n\n\nb\nc\n\n".lines("", chomp: true)]
      assert_equal [["ab\n"], []], ["ab\n".lines(nil), "".lines("x")]
      got = [] #: Array[String]
      "a b c".each_line(" ") { |l| got << l }
      assert_equal ["a ", "b ", "c"], got
    end

    def test_lines_block_and_crlf_paragraphs
      got = [] #: Array[String]
      s = "one\ntwo"
      assert_same s, s.lines { |l| got << l }
      assert_equal ["one\n", "two"], got
      assert_equal ["hello\nworld\r\n\r\n", "and\nuniverse\n\r\n"], "hello\nworld\r\n\r\n\nand\nuniverse\n\r\n\n\n\n".lines("")
      assert_equal ["a", "b"], "a\r\n\r\nb".lines("", chomp: true)
      assert_equal ["a\r\r\n\n", "b"], "a\r\r\n\nb".lines("")
    end

    # split with no separator (or nil) splits on runs of ASCII whitespace.
    def test_split_with_no_separator_or
      assert_equal ["one", "two", "three"], "one two  three".split
      assert_equal ["lead", "and", "trail"], "  lead and trail  ".split
      assert_equal ["tabs", "and", "newlines"], "tabs\tand\nnewlines".split
      assert_equal [], "".split
      assert_equal [], "   ".split
      assert_equal ["a", "b"], "a b".split(nil)
      assert_equal ["solo"], "solo".split
    end

    # split with a string drops trailing empties but keeps leading and inner ones.
    def test_split_with_a_string_drops
      assert_equal ["a", "b", "", "c"], "a,b,,c,,".split(",")
      assert_equal ["", "a"], ",a".split(",")
      assert_equal [], "".split(",")
      assert_equal [], ",,,".split(",")
      assert_equal ["a", "b"], "a--b--".split("--")
      assert_equal ["abc"], "abc".split("x")
      assert_equal 2, "a,b".split(",").size
      whole = "whole"
      refute whole.split(",").fetch(0).equal?(whole), "a part is a new String even when it is the whole receiver"
    end

    # split("") yields characters.
    def test_split_yields_characters
      assert_equal ["a", "b", "c"], "abc".split("")
      assert_equal [], "".split("")
      assert_equal ["h", "é", "l", "l", "o"], "héllo".split("")
    end

    # Round trips through Array methods.
    def test_round_trips_through_array_methods
      assert_equal [1, 2, 3], "1,2,3".split(",").map(&:to_i)
      assert_equal "c+b+a", "a-b-c".split("-").reverse.join("+")
      assert_equal "cba", "abc".chars.reverse.join
      assert_equal "The Quick Brown", "the quick brown".split.map(&:capitalize).join(" ")
      assert_equal "v", "k=v".split("=")[1]
      assert_nil "k=".split("=")[1]
    end
  end

  class StringSymbolTest < Minitest::Test
    # Decision 23: Symbol is its own type, never equal to the String of the same name.
    def test_symbol_matches_as_its_name
      assert_equal 0, (:one_or_more_greedy =~ /\A(?:zero_or_one|one_or_more)(?:_greedy|_reluctant)?\z/x)
      assert_nil(:sometimes =~ /\Anever/)
      assert(:zero_or_one.match?(/or/))
      refute(:plain.match?(/\d/))
      assert_equal "or_", :zero_or_one.match(/or_/)[0]
      assert(:abc !~ /x/)
    end

    def test_decision_23_symbol_is_its
      a = :apple
      assert_equal -1, (a <=> :banana)
      assert_equal 0, (a <=> :apple)
      assert_equal 1, (:b <=> :a)
      assert_equal -1, (:a <=> :ab)
      assert_equal true, (a == :apple)
      assert_equal false, (a == "apple")
      assert_equal true, (a != :x)
      assert_equal false, ("apple" == a)
      assert_equal true, (a.to_s == "apple")
      assert_equal true, (a == "apple".to_sym)
      assert_equal "apple", a.to_s
      assert_equal "apple", a.name
      assert_equal :apple, a.to_sym
      assert_equal :apple, a
      assert_equal 5, a.size
      assert_equal 5, :"héllo".size
      assert_equal 0, :"".size
      assert_equal true, (a.hash == :apple.hash)
      assert_equal false, (a.hash == :pear.hash)
    end

    # Comparable on Symbol
    def test_comparable_on_symbol
      a = :apple
      assert_equal true, (a < :b)
      assert_equal true, (a >= :apple)
      assert_equal true, (:z > :a)
      assert_equal true, (:a <= :a)
      assert_equal true, a.between?(:a, :b)
      assert_equal :m, :zz.clamp(:a, :m)
      assert_equal :b, :b.clamp(:a, :m)
    end

    # Symbol#inspect quotes only names that would not read back bare.
    def test_symbol_inspect_quotes_only_names
      syms = [:abc, :"a b", :a?, :b!, :c=, :[], :[]=, :+, :-, :-@, :+@, :<=>, :==, :===, :=~] #: Array[Symbol]
      syms += [:!, :!=, :!~, :<<, :>>, :<=, :>=, :**, :%, :/, :*, :&, :|, :^, :~, :<, :>]
      syms += [:"foo-bar", :"9a", :"", :A, :Abc?, :_x, :"a?b", :"a==", :"?", :"=", :"[]?", :call, :"a\nb", :"q\"q"]
      assert_equal [":abc", ":\"a b\"", ":a?", ":b!", ":c=", ":[]", ":[]=", ":+", ":-", ":-@", ":+@", ":<=>", ":==", ":===", ":=~"], syms[0, 15].map(&:inspect)
      assert_equal [":!", ":!=", ":!~", ":<<", ":>>", ":<=", ":>=", ":**", ":%", ":/", ":*", ":&", ":|", ":^", ":~", ":<", ":>"], syms[15, 17].map(&:inspect)
      assert_equal [":\"foo-bar\"", ":\"9a\"", ":\"\"", ":A", ":Abc?", ":_x", ":\"a?b\"", ":\"a==\"", ":\"?\"", ":\"=\"", ":\"[]?\"", ":call", ":\"a\\nb\"", ":\"q\\\"q\""], syms[32, 14].map(&:inspect)
      assert_equal 46, syms.size
    end

    # to_s gives the bare name, whatever inspect does.
    def test_to_s_gives_the_bare
      assert_equal "a b", :"a b".to_s
      assert_equal "+", :+.to_s
      assert_equal "q\"q", :"q\"q".to_s
    end

    # Sorting, min/max and &:sym blocks.
    def test_sorting_min_max_and_sym
      assert_equal [:a, :b, :c], [:b, :a, :c].sort
      assert_equal :b, [:b, :a].max
      assert_equal :a, [:b, :a].min
      assert_equal ["x", "y"], [:x, :y].map(&:to_s)
      assert_equal [:p, :q], %w[p q].map(&:to_sym)
      assert_equal [2, 4], %i[up down].map(&:size)
    end

    # case/when matches symbols by identity of name.
    def test_case_when_matches_symbols_by
      got = [:pear, :apple, :fig].map do |fruit|
        case fruit
        when :pear then "pear"
        when :apple then "apple!"
        else "other #{fruit}"
        end
      end
      assert_equal ["pear", "apple!", "other fig"], got
    end

    # Symbols as hash keys; Hash#inspect prints them as labels (decision 34).
    def test_symbols_as_hash_keys_hash
      config = { port: 8080, host: "localhost" } #: Hash[Symbol, untyped]
      assert_equal 8080, config[:port]
      assert_equal "localhost", config[:host]
      assert_equal [:port, :host], config.keys
      assert_nil config[:nope]
      counts = {} #: Hash[Symbol, Integer]
      [:a, :b, :a].each { |k| counts[k] = (counts[k] || 0) + 1 }
      assert_equal "{a: 2, b: 1}", counts.inspect
      assert_equal true, counts.key?(:a)
      assert_equal "hi x", string_greet(name: "x")
      assert_equal "hi y", string_greet(:name => "y")
      assert_equal "hi z", string_greet({ name: "z" })
      assert_equal true, :sym.frozen?
      assert_equal false, :sym.nil?
      assert_equal "interp", "#{:interp}"
    end

    # Symbols inside tuples (sort keys), tally/group_by/min_by, and as Hash values.
    def test_symbols_inside_tuples_sort_keys
      pairs = [[:b, 1], [:a, 2], [:a, 1]]
      assert_equal [[:a, 1], [:a, 2], [:b, 1]], pairs.sort
      assert_equal "{b: 1, a: 2}", pairs.map(&:first).tally.inspect
      assert_equal [:b, 1], pairs.max
      sp = [["b", :x], ["a", :y]]
      assert_equal [["a", :y], ["b", :x]], sp.sort
      by_name = { "a" => :x, "b c" => :"y z" } #: Hash[String, Symbol]
      assert_equal "{\"a\" => :x, \"b c\" => :\"y z\"}", by_name.inspect
      assert_equal [:x, :"y z"], by_name.values
      ss = %i[b a c]
      assert_equal [:c, :b, :a], ss.sort.reverse
      assert_equal ["B", "A", "C"], ss.map(&:to_s).map(&:upcase)
      assert_equal :a, ss.min_by(&:to_s)
      assert_equal true, ss.include?(:a)
      assert_equal [:a, :b, :c], ss.sort_by { |x| x.to_s }
      assert_equal "{1 => [:b, :a, :c]}", ss.group_by(&:size).inspect
    end
  end

  class StringTransformTest < Minitest::Test
    # Case mapping on ASCII and on letters with a single-rune upper/lower form.
    def test_case_mapping_on_ascii_and
      assert_equal "HELLO, WORLD", "Hello, World".upcase
      assert_equal "hello, world", "Hello, World".downcase
      assert_equal "", "".upcase
      assert_equal "ÀÉÎÕÜ", "àéîõü".upcase
      assert_equal "àéîõü", "ÀÉÎÕÜ".downcase
      assert_equal "Ÿ", "ÿ".upcase
      assert_equal "σ", "Σ".downcase
      assert_equal "123 !?", "123 !?".upcase
      assert_equal "mixed 42", "MiXeD 42".downcase
    end

    # capitalize lowercases the rest; a non-letter first char stays as is.
    def test_capitalize_lowercases_the_rest_a
      assert_equal "Hello world", "hELLO wORLD".capitalize
      assert_equal "", "".capitalize
      assert_equal "123abc", "123abc".capitalize
      assert_equal " x", " x".capitalize
      assert_equal "École", "éCOLE".capitalize
      assert_equal "A", "a".capitalize
      assert_equal "Abc", "ABC".capitalize
    end

    # reverse works on characters, so multibyte text survives.
    def test_reverse_works_on_characters_so
      assert_equal "olléh", "héllo".reverse
      assert_equal "", "".reverse
      assert_equal "b😀a", "a😀b".reverse
      assert_equal "ab", "ab".reverse.reverse
    end

    # strip family: ASCII whitespace only in these inputs.
    def test_strip_family_ascii_whitespace_only
      assert_equal "padded", "  padded  ".strip
      assert_equal "x", " \t\n\v\f\rx \t\n\v\f\r".strip
      assert_equal "", "".strip
      assert_equal "", "   ".strip
      assert_equal "x \t\n\v\f\r", " \t\n\v\f\rx \t\n\v\f\r".lstrip
      assert_equal " \t\n\v\f\rx", " \t\n\v\f\rx \t\n\v\f\r".rstrip
      assert_equal "in side  ", "  in side  ".lstrip
      assert_equal "  in side", "  in side  ".rstrip
      assert_equal "x", "x".lstrip
    end

    # Ruby 4.0's strip selectors: tr-style sets, a char goes when every set holds it.
    def test_strip_selectors
      assert_equal "o", "llo".strip("lo", "l")
      assert_equal "ell", "ello".strip("aeiou", "^e")
      assert_equal "he", "hello".strip("l-o")
      assert_equal "hixx", "xxhixx".lstrip("x")
      assert_equal "xxhi", "xxhixx".rstrip("x")
      assert_equal "hell yeah", "hell yeah".strip("")
      assert_raises(ArgumentError) { "hello".strip("h-e") }
    end

    # Two case options: only :turkic with :lithuanian; a splat picks the arity at run time.
    def test_case_two_options
      assert_equal "İ", "i".upcase(:turkic, :lithuanian)
      assert_equal "ı", "I".downcase(:lithuanian, :turkic)
      assert_equal "İı", "iI".swapcase(:turkic, :lithuanian)
      opts = %i[turkic lithuanian]
      assert_equal "ı", "I".downcase(*opts)
      e = assert_raises(ArgumentError) { "i".upcase(:turkic, :ascii) }
      assert_equal "invalid second option", e.message
      e = assert_raises(ArgumentError) { "i".upcase(:ascii, :turkic) }
      assert_equal "too many options", e.message
    end

    # chomp removes exactly one trailing \n, \r\n or \r.
    def test_chomp_removes_exactly_one_trailing
      assert_equal "a", "a\n".chomp
      assert_equal "a", "a\r\n".chomp
      assert_equal "a", "a\r".chomp
      assert_equal "a\n", "a\n\n".chomp
      assert_equal "a\n", "a\n\r".chomp
      assert_equal "a\r", "a\r\r\n".chomp
      assert_equal "a", "a".chomp
      assert_equal "", "".chomp
      assert_equal "", "\n".chomp
    end

    # Justification pads by character count; odd padding goes to the right in center.
    def test_justification_pads_by_character_count
      assert_equal "  x  ", "x".center(5)
      assert_equal " ab  ", "ab".center(5)
      assert_equal " abc  ", "abc".center(6)
      assert_equal "  héllo  ", "héllo".center(9)
      assert_equal "abc", "abc".center(2)
      assert_equal "abc", "abc".center(-1)
      assert_equal "   ", "".center(3)
      assert_equal "abc", "abc".center(3)
      assert_equal "x  ", "x".ljust(3)
      assert_equal "é  ", "é".ljust(3)
      assert_equal "abc", "abc".ljust(0)
      assert_equal "abc", "abc".ljust(-2)
      assert_equal "  x", "x".rjust(3)
      assert_equal "  é", "é".rjust(3)
      assert_equal "abc", "abc".rjust(-5)
      assert_equal "  ", "".rjust(2)
      assert_equal "|id  |  7|", "|" + "id".ljust(4) + "|" + "7".rjust(3) + "|"
    end

    # sub replaces the first match of a literal pattern, gsub all of them.
    def test_sub_replaces_the_first_match
      assert_equal "heLlo", "hello".sub("l", "L")
      assert_equal "heLLo", "hello".gsub("l", "L")
      assert_equal "baa", "aaa".sub("a", "b")
      assert_equal "a-b-c", "a.b.c".gsub(".", "-")
      assert_equal "abc", "abc".gsub("x", "y")
      assert_equal "", "abc".gsub("abc", "")
      assert_equal "-a-b-c-", "abc".gsub("", "-")
      assert_equal "-abc", "abc".sub("", "-")
      assert_equal "x", "".gsub("", "x")
      assert_equal "héllo world", "héllo wörld".gsub("ö", "o")
      assert_equal "bb", "aaaa".gsub("aa", "b")
      assert_equal "a+b", "a*b".sub("*", "+")
    end

    # tr maps characters one to one; a short to-list repeats its last character.
    def test_tr_maps_characters_one_to
      assert_equal "hippo", "hello".tr("el", "ip")
      assert_equal "hxxxx", "hello".tr("elo", "x")
      assert_equal "hello", "héllo".tr("é", "e")
      assert_equal "hello", "hello".tr("xyz", "abc")
      assert_equal "", "".tr("a", "b")
      assert_equal "cabcab", "abcabc".tr("abc", "cab")
    end

    # Chained transforms keep each intermediate result immutable.
    def test_chained_transforms_keep_each_intermediate
      s = "  Mixed Case  "
      t = s.strip.downcase.tr(" ", "_")
      assert_equal "mixed_case", t
      assert_equal "  Mixed Case  ", s
      assert_equal "ABAB CD ", "ab".upcase * 2 + "cd".center(4).upcase
    end
  end

  class StringDynamicTest < Minitest::Test
    # Decision 23 at run time: a type switch tells String from Symbol although both are Go strings.
    def test_decision_23_at_run_time
      vals = ["str", :sym, 1, nil, "", :""] #: Array[untyped]
      kinds = vals.map do |v|
        case v
        when String then "String #{v.size}"
        when Symbol then "Symbol #{v.inspect}"
        when nil then "nil"
        else "other"
        end
      end
      assert_equal ["String 3", "Symbol :sym", "other", "nil", "String 0", "Symbol :\"\""], kinds
      tests = vals.map { |v| "#{v.is_a?(String)} #{v.is_a?(Symbol)} #{v.inspect}" }
      assert_equal ["true false \"str\"", "false true :sym", "false false 1", "false false nil", "true false \"\"", "false true :\"\""], tests
      assert_equal ["str", "sym", "1", "", "", ""], vals.map(&:to_s)
      assert_equal ["\"str\"", ":sym", "1", "nil", "\"\"", ":\"\""], vals.map(&:inspect)
    end

    # Untyped Hash keys: "a" and :a are different keys.
    def test_untyped_hash_keys_a_and
      h = {} #: Hash[untyped, Integer]
      h["a"] = 1
      h[:a] = 2
      h["a"] = 3
      assert_equal 2, h.size
      assert_equal "{\"a\" => 3, a: 2}", h.inspect
      assert_equal 3, h["a"]
      assert_equal 2, h[:a]
      assert_nil h["b"]
      assert_equal ["a", :a], ["a", :a, "a", :a].uniq
    end

    # Decision 32: String methods called on an untyped value.
    def test_decision_32_string_methods_called
      u = "Hello" #: untyped
      assert_equal "HELLO", u.upcase
      assert_equal 5, u.size
      assert_equal "e", u[1]
      assert_equal "Hello!", (u + "!")
      assert_equal ["He", "", "o"], u.split("l")
      assert_equal true, u.start_with?("He")
      assert_equal 2, u.index("l")
      assert_equal "\"Hello\"", u.inspect
      assert_equal true, u == "Hello"
      assert_equal true, u.equal?(u)
      assert_equal "  Hello  ", u.center(9)
      assert_equal :Hello, u.to_sym
      assert_equal 5, u.chars.size
      assert_equal "Hello!", "#{u}!"
      assert_equal "hello", u.to_s.downcase
      s = :sym #: untyped
      assert_equal "sym", s.to_s
      assert_equal ":sym", s.inspect
      assert_equal 3, s.size
      assert_equal true, s == :sym
      assert_equal false, (s == "sym")
      assert_equal :sym, s.to_sym
      assert_equal -1, (s <=> :syn)
      assert_equal "Hello sym", "#{u} #{s}"
    end

    # Arity and argument types are checked like MRI; unknown methods raise NoMethodError.
    def test_arity_and_argument_types_are
      u = "Hello" #: untyped
      e = assert_raises(ArgumentError) { u.reverse(1) }
      assert_equal "wrong number of arguments (given 1, expected 0)", e.message
      assert_raises(TypeError) { u + 1 } # message wording: dynamic_bug_type_error_message
      assert_raises(NoMethodError) { u.no_such_method }
    end

    # respond_to?, send and class on literal receivers.
    def test_respond_to_send_and_class
      assert_equal true, "abc".respond_to?(:upcase)
      assert_equal false, "abc".respond_to?(:foo)
      assert_equal true, :a.respond_to?(:size)
      assert_equal "ABC", "abc".send(:upcase)
      assert_equal "  abc  ", "abc".public_send(:center, 7)
      assert_equal "a", :a.send(:to_s)
      assert_equal "xy", "x".send(:+, "y")
      assert_equal String, "a".class
      assert_equal "String", "a".class.name
      assert_equal true, "a".is_a?(Comparable)
      assert_equal true, "a".is_a?(Object)
      assert_equal true, "a".is_a?(String)
      assert_equal false, "a".kind_of?(Symbol)
      d = string_ident(" Hello\n")
      assert_equal " Hello\n Hello\n", (d * 2)
      assert_equal false, d.between?("a", "z")
      assert_equal "A", d.clamp("A", "B")
      assert_equal "Hello", d.strip
      assert_equal " Hello", d.chomp
      assert_equal "Hello\n", d.lstrip
      assert_equal " Hello", d.rstrip
      assert_equal "\nolleH ", d.reverse
      assert_equal " hello\n", d.capitalize
      assert_equal " hello\n", d.downcase
      assert_equal :" Hello\n", d.to_sym
      assert_equal false, d.nil?
      assert_equal " Hello\n", d.dup
      assert_equal " ", d[0]
      assert_equal "\n", d[-1]
      assert_nil d[99]
      assert_nil d.index("z")
      assert_equal ["Hello"], d.split
      assert_equal ["Hello"], d.split(nil)
      assert_equal [" He", "", "o\n"], d.split("l")
      assert_equal " Hello\n  ", d.ljust(9)
      assert_equal "   Hello\n", d.rjust(9)
      assert_equal 7, d.length
      assert_equal 7, d.bytesize
      assert_equal false, d.empty?
      assert_equal [" Hello\n"], d.lines
      assert_equal 32, d.ord
      assert_equal true, d.include?("e")
      assert_equal true, d.end_with?("\n")
      assert_equal 7, d.chars.size
      assert_equal " HeLlo\n", d.sub("l", "L")
      assert_equal " HeLLo\n", d.gsub("l", "L")
      assert_equal " He001\n", d.tr("lo", "01")
      assert_equal "Hello!", "#{d.strip}!"
      assert_equal true, (d == " Hello\n")
      assert_equal false, (d != " Hello\n")
      assert_equal true, (" Hello\n" == d)
      num = string_ident("42")
      assert_equal 43, num.to_i + 1
      assert_equal 42.0, num.to_f
      assert_equal 84, (num.to_i * 2)
      ds = string_ident(:sy)
      assert_equal "sy", ds.to_s
      assert_equal ":sy", ds.inspect
      assert_equal 2, ds.size
      assert_equal "sy", ds.name
      assert_equal true, (ds == :sy)
      assert_equal false, (ds == "sy")
      assert_equal :sy, ds.to_sym
      assert_equal "sy", "#{ds}"
      dn = string_ident(nil)
      assert_equal "[]", "[#{dn}]"
      assert_equal "", dn.to_s
      assert_equal "nil", dn.inspect
      assert_raises(TypeError) { d.center("x") }
      err = begin # rugaroo's dynamic argument check (decision 20) words this TypeError differently from MRI's Regexp check
        d.split(1)
        nil
      rescue TypeError => e
        e
      end
      assert_equal false, err.nil?
      assert_raises(ArgumentError) { d.sub("a") }
    end
  end

  class StringBugSymbolInspectTest < Minitest::Test
    def test_section_0
      assert_equal ":é", :"é".inspect
      assert_equal ":@iv", :"@iv".inspect
      assert_equal ":@@cv", :"@@cv".inspect
      assert_equal ":$g", :"$g".inspect
      assert_equal ":$1", :"$1".inspect
      assert_equal ":`", :"`".inspect
      assert_equal ":\"a?=\"", :"a?=".inspect
      assert_equal ":A?", :"A?".inspect
      assert_equal ":A=", :"A=".inspect
      assert_equal ":\"a!=\"", :"a!=".inspect
      assert_equal ":\"@1\"", :"@1".inspect
      assert_equal ":\"@a?\"", :"@a?".inspect
      assert_equal ":\"@@\"", :"@@".inspect
      assert_equal ":@é", :"@é".inspect
      assert_equal ":\"$\"", :"$".inspect
      assert_equal ":$-w", :"$-w".inspect
      assert_equal ":\"$-\"", :"$-".inspect
      assert_equal ":\"$-ww\"", :"$-ww".inspect
      assert_equal ":$12", :"$12".inspect
      assert_equal ":\"$01\"", :"$01".inspect
      assert_equal ":$0", :"$0".inspect
      assert_equal ":\"$ab?\"", :"$ab?".inspect
      assert_equal ":$\\", :"$\\".inspect
      assert_equal ":$`", :"$`".inspect
      assert_equal ":$'", :"$'".inspect
      assert_equal ":\"$%\"", :"$%".inspect
      assert_equal ":\"~@\"", :"~@".inspect
      assert_equal ":\"!@\"", :"!@".inspect
      assert_equal ":\"&.\"", :"&.".inspect
      assert_equal ":\"=\"", :"=".inspect
    end
  end

  class StringBugsTest < Minitest::Test
    # adjacent literals and a line continuation concatenate
    def test_adjacent_literals_and_a_line
      n_interp = 1
      assert_equal "tu1v", "t" "u" "#{n_interp}" 'v'
      assert_equal "total: 1 items", "total: #{n_interp} " \
        "items"
    end

    # clamp with min > max raises
    def test_clamp_with_min_max_raises
      e = assert_raises(ArgumentError) { "b".clamp("c", "a") }
      assert_equal "min argument must be less than or equal to max argument", e.message
      foo_obj = Foo.new
      assert_equal true, foo_obj.to_s.start_with?("#<StringTests::Foo:0x")
      assert_equal true, foo_obj.to_s.end_with?(">")
      assert_equal true, "#{foo_obj}".include?(":0x")
      assert_equal true, foo_obj.inspect.start_with?("#<StringTests::Foo:0x")
      fmt = Fmt.new
      assert_equal "<s>|\"s\"", fmt.show("s")
      assert_equal "<12>|12", fmt.show(12)
      assert_equal "<2.5>|2.5", fmt.show(2.5)
      assert_equal "<sym>|:sym", fmt.show(:sym)
      assert_equal "<ab>|\"ab\"", fmt.show("a" + "b")
      assert_equal "<>|nil", fmt.show(nil)
    end

    # invalid UTF-8 bytes inspect as \xNN
    def test_invalid_utf_8_bytes_inspect
      assert_equal "\"\\xFF\"", "\xff".inspect
      assert_equal "\"a\\xE1b\"", "a\xe1b".inspect
    end

    # String#* with a negative count raises
    def test_string_with_a_negative_count
      e = assert_raises(ArgumentError) { "ab" * -1 }
      assert_equal "negative argument", e.message
    end

    # != compares by value, not identity
    def test_compares_by_value_not_identity
      ch = "abc".chars[1]
      assert_equal false, (ch != "b")
      built = "a" + "b"
      assert_equal false, (built != "ab")
      assert_equal false, ("x".upcase != "X")
      assert_equal false, ("ab".dup != "ab")
      ne_count = 0
      "abc".each_char { |c| ne_count += 1 if c != "b" }
      assert_equal 2, ne_count
      assert_equal false, ("b" != "abc"[1])
      assert_equal "String", string_kind("a")
      assert_equal "Symbol", string_kind(:a)
      assert_equal "a|\"a\"|true|false", desc("a")
      assert_equal "a|:a|false|true", desc(:a)
      assert_equal "ab|\"ab\"|true|false", desc("a" + "b")
      assert_equal "1|1|false|false", desc(1)
      objs = ["s", :t, 2.5] #: Array[Object]
      assert_equal ["s", "t", "2.5"], objs.map { |o| o.to_s }
      assert_equal ["s", :t, 2.5], objs
    end

    # ord on an empty string raises
    def test_ord_on_an_empty_string
      e = assert_raises(ArgumentError) { "".ord }
      assert_equal "empty string", e.message
    end

    # split(" ") is awk-style whitespace splitting
    def test_split_is_awk_style_whitespace
      assert_equal ["a", "b"], "a  b ".split(" ")
      assert_equal ["a", "b"], " a b".split(" ")
    end

    # awk-style split only breaks on ASCII whitespace
    def test_awk_style_split_only_breaks
      assert_equal ["a b　c", "d"], "a\u00a0b\u3000c d".split
      assert_equal 1, "x\u00a0y".split(nil).size
    end

    # sub/gsub replacement strings honor backreferences
    def test_sub_gsub_replacement_strings_honor
      assert_equal "abbc", "abc".sub("b", "\\0\\0")
      assert_equal "abb", "a'b".gsub("'", "\\'")
      assert_equal "x<->y", "x-y".gsub("-", "<\\&>")
      assert_equal "aac", "abc".gsub("b", "\\`")
      assert_equal "a[]c", "abc".sub("b", "[\\1]")
      assert_equal "\\", "a".sub("a", "\\\\")
    end

    # to_f parses the longest numeric prefix
    def test_to_f_parses_the_longest
      assert_equal 3.5, "3.5abc".to_f
      assert_equal 1.5, "1.5 kg".to_f
      assert_equal 1.0, "1e".to_f
      assert_equal 1.5, "1.5.3".to_f
      assert_equal 1.0, "1__0".to_f
      assert_equal 150.0, "  +1.5e2x".to_f
      assert_equal 0.0, "Infinity".to_f
      assert_equal 0.0, "NaN".to_f
      assert_equal 0.0, "inf".to_f
      assert_equal 0.0, "0x1p3".to_f
    end

    # to_i accepts underscores between digits
    def test_to_i_accepts_underscores_between
      assert_equal 1000, "1_000".to_i
      assert_equal 12345, "12_345xyz".to_i
    end

    # tr with a repeated from-char uses its first mapping
    def test_tr_with_a_repeated_from
      assert_equal "heyyo", "hello".tr("ll", "xy")
    end

    # tr with an empty to-set deletes
    def test_tr_with_an_empty_to
      assert_equal "heo", "hello".tr("l", "")
    end

    # tr ranges and ^ negation
    def test_tr_ranges_and_negation
      assert_equal "ifmmp", "hello".tr("a-y", "b-z")
      assert_equal "**ll*", "hello".tr("^l", "*")
    end

    # strip/to_i/to_f do not treat Unicode spaces as whitespace
    def test_strip_to_i_to_f
      assert_equal " x ", "\u00a0x\u00a0".strip
      assert_equal "　x", "\u3000x".strip
      assert_equal 0, "\u00a012".to_i
      assert_equal 0, "\u300012".to_i
      assert_equal 0.0, "\u00a01.5".to_f
      assert_equal String, string_ident_class("a").class
      assert_equal Symbol, string_ident_class(:a).class
      s_cmp = string_ident_cmp("b")
      assert_equal 1, (s_cmp <=> "a")
      assert_equal 0, (s_cmp <=> "b")
      y_cmp = string_ident_cmp(:b)
      assert_equal -1, (y_cmp <=> :c)
    end

    # case mapping follows Unicode special casing
    def test_case_mapping_follows_unicode_special
      assert_equal "STRASSE", "straße".upcase
      assert_equal "Ss", "ß".capitalize
      assert_equal "i̇", "İ".downcase
      assert_equal "FF", "ﬀ".upcase
      assert_equal "ǅa", "ǆa".capitalize
    end

    # Non-printable non-ASCII is \uXXXX (\u{X} above U+FFFF); format (Cf) and private-use characters print raw, like MRI.
    def test_non_printable_non_ascii_is
      assert_equal "\"\\u0085|\\u2028|\\u2029| |­|​|\"", "\u0085| | | |­|​|".inspect
      assert_equal "\"\\u{10FFFF}|󠀁|😀|�|é\"", "\u{10FFFF}|\u{E0001}|\u{1F600}|�|é".inspect
    end

    # Invalid bytes are \xNN, one per byte; a surrogate encoding is invalid too.
    def test_invalid_bytes_are_xnn_one
      assert_equal "\"\\xED\\xA0\\x80|\\xE1\\x80|\\xC3\"", "\xed\xa0\x80|\xe1\x80|\xc3".inspect
    end

    # Named escapes and the #{ #$ #@ guard still apply around them.
    def test_named_escapes_and_the_guard
      assert_equal "\"\\e\\a\\b\\f\\v\\u0085\\\#{x}\\\#$y\\\#@z#a\"", "\e\a\b\f\v\u0085\#{x}\#$y\#@z#a".inspect
      assert_equal "[\"\\u2028\", \"\\xFF\"]", [" ", "\xff"].inspect
    end

    # ASCII-only symbols are US-ASCII in MRI, so controls stay \xNN.
    def test_ascii_only_symbols_are_us
      assert_equal ":\"a\\x00b\"", :"a\x00b".inspect
      assert_equal "\"\\u0001\\u007F\\e\"", "\x01\x7f\e".inspect # a UTF-8 string's controls; a Symbol's are \x00
      assert_equal "{\"a\\x7F\": 1}", { "a\x7f": 1 }.inspect
    end
  end

  class StringNilReceiverTest < Minitest::Test
    # Decision 20: calling a method on a nil String? raises NoMethodError, like MRI.
    def test_decision_20_calling_a_method
      s = "abc"
      c = s[5]
      assert_raises(NoMethodError) { c.upcase }
    end

    # Narrowing makes the call safe; to_s/inspect/nil? are fine on nil itself.
    def test_narrowing_makes_the_call_safe
      s = "abc"
      c = s[5]
      assert_equal true, c.nil?
      assert_equal "", c.to_s
      assert_equal "nil", c.inspect
      assert_equal true, (c == nil)
      d = s[1]
      up = d ? d.upcase : "unreached"
      assert_equal "B", up
      e = s[-1] || "fallback"
      assert_equal "c", e
      assert_equal "fallback", (s[7] || "fallback")
      x = s.index("q")
      assert_equal -1, x ? x + 1 : -1
      assert_equal "A", string_label(s[0])
      assert_equal "none", string_label(s[3])
    end
  end

  # ruby/spec core/symbol gaps (#49)
  class StringRubySpecSymbolTest < Minitest::Test
    def test_symbol_string_methods
      assert_equal [2, true, false], [:ab.length, :"".empty?, :a.empty?]
      assert_equal %i[AB ab Ab aB b ba], [:ab.upcase, :AB.downcase, :ab.capitalize, :Ab.swapcase, :a.succ, :az.next]
      assert_equal [0, 1, true], [:a.casecmp(:A), :b.casecmp(:a), :a.casecmp?(:A)]
      assert_equal [true, false, true], [:abc.start_with?("a"), :abc.start_with?("b"), :abc.end_with?("bc")]
      assert_equal ["a", "b", "bc", "ab"], [:a.id2name, :abc[1], :abc[1, 2], :abc[0..1]]
      assert_nil :abc[5]
    end
  end

  # ruby/spec core/string, core/matchdata and core/regexp gaps (#49)
  class StringRubySpecTest < Minitest::Test
    def test_byte_methods
      assert_equal [3, nil, 3, 4], ["abcb".rindex("b"), "abc".rindex("z"), "héllo".byteindex("l"), "héllo".byterindex("l")]
      assert_equal ["é", nil, "", "c"], ["héllo".byteslice(1, 2), "abc".byteslice(3), "abc".byteslice(3, 1), "abc".byteslice(-1)]
      assert_equal [195, nil, 195], ["é".getbyte(0), "é".getbyte(5), "ab".sum]
      assert_equal [104, 233], "hé".codepoints
      bytes = [] #: Array[Integer]
      "hé".each_byte { |b| bytes << b }
      "hé".each_codepoint { |c| bytes << c }
      assert_equal [104, 195, 169, 104, 233], bytes
    end

    def test_upto_past_ascii
      out = []
      "B".upto("é") { |s| out << s }
      assert_equal 701, out.size
      assert_equal "ZZ", out.last
      out = []
      "Y".upto("b") { |s| out << s }
      assert_equal ["Y", "Z", "[", "\\", "]", "^", "_", "`", "a", "b"], out
    end

    # A match that is its own replacement: MRI answers the String, nil only when nothing matched.
    def test_bangs_that_change_nothing
      s = "abc".dup
      assert_equal "abc", s.sub!(/b/, "b")
      assert_equal "abc", s.sub!("b", "b")
      assert_equal "abc", s.gsub!(/b/, { "b" => "b" })
      assert_equal "abc", s.sub!(/$/, "")
      assert_equal "abc", s.sub!(/B/i, "b")
      assert_equal "abc", s.tr!("a-c", "a-c")
      assert_equal "abc", s.tr_s!("a", "a")
      assert_nil s.sub!(/x/, "x")
      assert_nil s.gsub!("x", "")
      assert_nil s.sub!(/\d+\z/, "")
      assert_nil s.tr!("x", "x")
      assert_nil s.tr!("x-z", "a-c")
      assert_nil s.delete!("z")
      assert_nil s.squeeze!
      assert_nil s.downcase!
      t = "abbbbab".dup
      assert_equal "abbbbab", t.gsub!(/\Aa|bab\z/, "ab")
    end

    def test_bangs_on_a_shared_string_that_change_nothing
      s = +"abc"
      t = s
      t << "d"
      assert_equal "abcd", s.sub!(/b/, "b")
      assert_equal "abcd", s.gsub!("b", "b")
      assert_equal "abcd", s.tr!("b", "b")
      assert_nil s.sub!(/x/, "x")
      assert_nil s.tr!("x", "x")
    end

    def test_upto
      out = [] #: Array[String]
      "a".upto("e") { |s| out << s }
      "9".upto("11") { |s| out << s }
      "09".upto("11") { |s| out << s }
      "az".upto("bc") { |s| out << s }
      "b".upto("a") { |s| out << s }
      assert_equal %w[a b c d e 9 10 11 09 10 11 az ba bb bc], out
    end

    def test_misc
      assert_equal [:a, "ab", true, false], ["a".intern, "ab".b, "a".eql?("a"), "a".eql?(:a)]
      assert_equal "\"a\\\"\\\\\\n\\e\\\#{x}\\u00E9\\u{1F600}\\x00\"", "a\"\\\n\e\#{x}é😀\x00".dump
    end

    def test_match_values_at_range
      m = /(...)(...)(...)/.match("foobarbaz") #: MatchData?
      m = nil if ARGV.size > 99
      assert_equal %w[foo bar], m&.values_at(1..2)
      assert_equal %w[bar baz], m&.values_at(2..)
      assert_equal %w[bar baz], m&.values_at(-2..)
      assert_equal %w[foobarbaz foo], m&.values_at(..1)
      assert_equal %w[foobarbaz foo bar], m&.values_at(0..-2)
      assert_equal ["bar", "baz", nil, nil], m&.values_at(2..5)
      assert_equal [], m&.values_at(1...1)
      assert_equal %w[foobarbaz foo bar baz], m&.values_at(0, 1..2, -1)
      err = begin
        m&.values_at(-9..1)
        nil
      rescue RangeError => e
        e
      end
      assert_kind_of RangeError, err
    end

    def test_matchdata
      m = "héllo world".match(/(?<first>l+)(?<o>o)? (?<w>w)(?<x>x)?/)
      refute_nil m
      return unless m

      assert_equal [5, 5, "héllo world"], [m.size, m.length, m.string]
      assert_equal %w[first o w x], m.names
      assert_equal({ "first" => "ll", "o" => "o", "w" => "w", "x" => nil }, m.named_captures)
      assert_equal ["ll", "o", nil, nil], m.values_at(1, 2, 4, 7)
      n = "homebrew/core/wget".match(%r{\A(?<user>[^/]+)/(?<repo>[^/]+)/(?<name>\w+)\z})
      assert_equal ["homebrew", "core", "wget", "homebrew/core/wget"], n&.values_at(:user, "repo", :name, 0)
      assert_equal ["ll", "w", "ll", 2, nil], [m[:first], m["w"], m.match(1), m.match_length(1), m.match_length(4)]
      assert_equal [2, 7, nil], [m.begin(0), m.end(0), m.begin(4)]
      assert_equal [2, 4], m.offset(1)
      assert_equal [nil, nil], m.offset(4)
      assert_equal [3, 8], m.byteoffset(0)
      assert_raises(IndexError) { m.begin(9) }
      assert_raises(IndexError) { m.match(9) }
    end

    def test_regexp_names
      assert_equal %w[a b], /(?<a>x)(?<b>y)(?<a>z)/.names
      assert_equal({ "a" => [1], "b" => [2] }, /(?<a>x)(?<b>y)/.named_captures)
      assert_equal [], /a/.names
      assert_equal "a\\.b\\*c", Regexp.quote("a.b*c")
    end
  end

  # ruby/spec language gaps (#49): /x regexps and named captures assigned to locals
  STRING_DATE_RE = /
    (\d{4}) - # year
    (\d{2}) - # month
    (\d{2})   # day
  /x

  class StringRubySpecRegexpSyntaxTest < Minitest::Test
    def test_extended_regexp
      m = "on 2024-03-09 ok".match(STRING_DATE_RE)
      assert_equal ["2024", "09"], [m&.[](1), m&.[](3)]
      assert_equal [true, 2], [STRING_DATE_RE.source.include?("year"), STRING_DATE_RE.options]
      assert_equal [0, 0, 0, 0], ["a b" =~ /a\ b/x, "a#b" =~ /a\#b/x, "a b" =~ /a[ ]b/x, "ab" =~ /a b/xi]
    end

    # #52: an interpolated /x regexp strips the values' spacing too; an embedded
    # Regexp's (?-mix:...) keeps its own, as does a (?-x) group
    def test_extended_interpolated
      w = "a b"
      r = /x y/
      assert_equal [0, nil, "/a b/x"], ["ab1" =~ /#{w} \d # digit
      /x, "a b1" =~ /#{w} \d/x, /#{w}/x.inspect]
      assert_equal [nil, 0, "(?-mix:x y) z"], ["x y z" =~ /#{r} z/x, "x yz" =~ /#{r} z/x, /#{r} z/x.source]
      assert_equal [0, 0, 0], ["a b" =~ /(?-x:a b)|#{w}/x, "a b" =~ /(?-x)a b/x, "ab c" =~ /a b(?-x) c/x]
    end

    def test_named_capture_locals
      line = "user=ann id=42"
      found = /user=(?<name>\w+) id=(?<id>\d+)/ =~ line
      assert_equal [0, "ann", "42"], [found, name, id]
      pos = /(?<word>z+)/ =~ "abc"
      assert_nil pos
      assert_nil word
    end
  end

  # ruby/spec core/string gaps (#49): unpack and unpack1
  class StringRubySpecUnpackTest < Minitest::Test
    def test_unpack_integers
      assert_equal [[97, 98, 99], [97, 98], [-1, 1], [97, 98, nil]], ["abc".unpack("C*"), "abc".unpack("c2"), "\xff\x01".b.unpack("c*"), "ab".unpack("C3")]
      assert_equal [[513, 1027], [258], [513], [16909060], [67305985], [16909060], [-1]],
                   ["\x01\x02\x03\x04".unpack("S*"), "\x01\x02".unpack("n"), "\x01\x02".unpack("v"), "\x01\x02\x03\x04".unpack("N"), "\x01\x02\x03\x04".unpack("V"), "\x01\x02\x03\x04".unpack("L>"), "\xff\xff".b.unpack("s")]
      assert_equal [[1], [-1]], ["\x01\x00\x00\x00\x00\x00\x00\x00".unpack("Q"), "\xff\xff\xff\xff\xff\xff\xff\xff".b.unpack("q")]
    end

    def test_unpack_offset
      bytes = "\x01\x02\x03\x04\x05\x06\x07\x08".b
      assert_equal [0x08070605], bytes.unpack("L<", offset: 4)
      assert_equal 0x0605, bytes.unpack1("S<", offset: 4)
      assert_equal [2], bytes.unpack("@1C", offset: 4) # `@` counts from the string's start, not the offset
      assert_equal [], bytes.unpack("C*", offset: 8)
      begin
        bytes.unpack1("C", offset: 9)
        flunk "no ArgumentError"
      rescue ArgumentError => e
        assert_equal "offset outside of string", e.message
      end
    end

    def test_unpack_strings
      assert_equal [["hello", "world"], ["hi"], ["hi", "there"], ["ab", "c"], [104, 233]],
                   ["hello world".unpack("a5 x a*"), "hi  \0".unpack("A*"), "hi\0there".unpack("Z*a*"), "abc".unpack("a2a"), "hé".unpack("U*")]
      assert_equal [["4142"], ["1424"], ["0100000101000010"], ["1000001001000010"], ["414"]],
                   ["AB".unpack("H*"), "AB".unpack("h*"), "AB".unpack("B*"), "AB".unpack("b*"), "AB".unpack("H3")]
      assert_equal [["hello"], "hello", 97, nil], ["aGVsbG8=".unpack("m"), "aGVsbG8=\n".unpack1("m"), "abc".unpack1("C"), "".unpack1("C")]
    end
  end

  # Array#pack and the rest of String#unpack (#54, decision 138); binary results compare as bytes since rugaroo's inspect has no binary encoding.
  class StringPackTest < Minitest::Test
    LONG = "hello world, this is long enough to wrap beyond forty five bytes!!" #: String

    def test_pack_strings
      assert_equal ["a", "ab\x00", "ab ", "ab\x00", "ab", "ab", "", "\x00"].map(&:bytes),
                   [["ab"].pack("a"), ["ab"].pack("a3"), ["ab"].pack("A3"), ["ab"].pack("Z*"), ["ab"].pack("Z2"), ["ab"].pack("A*"), ["ab"].pack("a0"), [nil].pack("a")].map(&:bytes)
      assert_equal [[0xb3, 0x20], [0xcd, 0], [0xb3, 0], [0x80], [0xa1, 0xf0, 0], [0x1a, 0x0f], [0x12, 0x30], [0x60]],
                   [["10110011001"].pack("B*"), ["10110011001"].pack("b10"), ["10110011001"].pack("B9"), ["1"].pack("B"),
                    ["a1F"].pack("H5"), ["a1F"].pack("h*"), ["xyz"].pack("H*"), ["2a3"].pack("B*")].map(&:bytes)
      assert_equal [[104, 195, 169, 240, 159, 152, 128], [0, 1, 127, 0x81, 0, 0xff, 0x7f, 0x81, 0x80, 0, 0xa0, 0x80, 0x80, 0x80, 0x80, 0]],
                   [[104, 233, 0x1F600].pack("U*").bytes, [0, 1, 127, 128, 16383, 16384, 2**40].pack("w*").bytes]
      assert_equal [237, 160, 128, 244, 144, 128, 128, 253, 191, 191, 191, 191, 191], [0xD800, 0x110000, 0x7fffffff].pack("U*").bytes # MRI's rb_uv_to_utf8
    end

    def test_pack_encodings
      assert_equal ["M:&5L;&\\@=V]R;&0L('1H:7,@:7,@;&]N9R!E;F]U9V@@=&\\@=W)A<\"!B97EO\n5;F0@9F]R='D@9FEV92!B>71E<R$A\n", "#:&5L\n", ""],
                   [[LONG].pack("u"), ["hello"].pack("u3")[0, 6], [""].pack("u")]
      assert_equal ["aGVsbG8gd29ybGQsIHRoaXMgaXMgbG9uZyBlbm91Z2ggdG8gd3JhcCBiZXlv\nbmQgZm9ydHkgZml2ZSBieXRlcyEh\n", "aGk=", "aGVs\nbG8=\n"],
                   [[LONG].pack("m"), ["hi"].pack("m0"), ["hello"].pack("m3")]
      assert_equal ["h=C3=A9llo =3D x =\n\nnext=\n", "h=C3=\n=A9l=\nlo=\n", "12=\n"], [["héllo = x \nnext"].pack("M"), ["héllo"].pack("M3"), [12].pack("M")]
      assert_equal [LONG, LONG, LONG, "héllo = x \nnext".bytes], [[LONG].pack("u").unpack1("u"), [LONG].pack("m").unpack1("m"), [LONG].pack("m0").unpack1("m0"), ["héllo = x \nnext"].pack("M").unpack1("M").bytes]
    end

    def test_pack_integers
      q = [1, 0, 0, 0, 0, 0, 0, 0, 254, 255, 255, 255, 255, 255, 255, 255, 44, 1, 0, 0, 0, 0, 0, 0]
      l = [1, 0, 0, 0, 254, 255, 255, 255, 44, 1, 0, 0]
      want = [[1, 254, 44], [1, 254, 44], [1, 0, 254, 255, 44, 1], [0, 1, 255, 254, 1, 44], l, [0, 0, 0, 1, 255, 255, 255, 254, 0, 0, 1, 44],
              [0, 1, 255, 254, 1, 44], [1, 0, 254, 255, 44, 1], l, [0, 0, 0, 0, 0, 0, 0, 1, 255, 255, 255, 255, 255, 255, 255, 254, 0, 0, 0, 0, 0, 0, 1, 44],
              q, q, q, l, l, q, q, [1, 0, 254, 255, 44, 1], q]
      assert_equal want, %w[C* c* S* s>* L* N* n* v* V* Q>* q* J* j<* I* i!* L_* l!* S!* Q!*].map { |f| [1, -2, 300].pack(f).bytes }
      assert_equal [[1, 254, 44], [0, 1, 255, 254, 1, 44], [1, 0, 0, 0, 0, 0, 0, 0]], [[1, -2, 300].pack("C*").bytes, [1, -2, 300].pack("n*").bytes, [1].pack("Q<").bytes]
      assert_equal [[1, -2, 300], [1, 65534, 300], [1, -2, 300], [1, -2]], [[1, -2, 300].pack("l<*").unpack("l<*"), [1, -2, 300].pack("n*").unpack("n*"), [1, -2, 300].pack("q>*").unpack("q>*"), [1.7, -2].pack("c*").unpack("c*")]
      assert_equal [[1], [1, 0, 2], [72057594037927936]], ["\x01\x00\x00\x00\x00\x00\x00\x00\x02\x00\x00\x00".unpack("L_"), "\x01\x00\x00\x00\x00\x00\x00\x00\x02\x00\x00\x00".unpack("i*"), "\x01\x00\x00\x00\x00\x00\x00\x00".unpack("L!>")]
    end

    def test_pack_floats
      assert_equal [[0, 0, 192, 63], [63, 192, 0, 0], [0, 0, 0, 0, 0, 0, 248, 63], [63, 248, 0, 0, 0, 0, 0, 0], [0, 0, 192, 63, 0, 0, 0, 64]],
                   [[1.5].pack("e").bytes, [1.5].pack("g").bytes, [1.5].pack("E").bytes, [1.5].pack("G").bytes, [1.5, 2].pack("e*").bytes]
      s = [1.5, 2].pack("e*")
      assert_equal [[1.5, 2.0], [1.5, 2.0, nil], [2.000000474974513], [nil, nil]], [s.unpack("e*"), s.unpack("e3"), s.unpack("E"), "ab".unpack("e2")]
      assert_equal [[0.1], [-3.25], [1.5]], [[0.1].pack("D").unpack("D"), [-3.25].pack("G").unpack("G"), [1.5].pack("f").unpack("f")]
    end

    def test_pack_positions
      got = %w[x x3 Cx2C CXC C3X2 C@3C C3@1 x* X* @ @* C*@0].map { |f| [1, 2, 3].pack(f).bytes }
      assert_equal [[0], [0, 0, 0], [1, 0, 0, 2], [2], [1], [1, 0, 0, 2], [1], [], [], [0], [], []], got
      assert_equal [[], [nil], [], [97], [nil], [97, 97], [97, 97], [97, 98, 98]],
                   ["abc".unpack("x*"), "abc".unpack("x*C"), "abc".unpack("@"), "abc".unpack("@C"), "abc".unpack("@*C"), "abc".unpack("C@0C"), "abc".unpack("CXC"), "abc".unpack("C2X*C")]
    end

    def test_unpack_rest
      w = [0x81, 0, 0x7f, 0xa0, 0x80, 0x80, 0x80, 0x80, 0, 0x81].pack("C*")
      assert_equal [[128, 127, 1099511627776], [128], [128, 127]], [w.unpack("w*"), w.unpack("w"), w.unpack("w2")]
      assert_equal [["hello "], "h\xC3\xA9llo = w\xC3\xB6rld\tx \nnextzz=XYrest".bytes],
                   ["#:&5L\n#;&\\@\n".unpack("u"), "h=C3=A9llo =3D w=\n=C3=B6rld\tx =\n\nnext=\r\nzz=XYrest".unpack1("M").bytes]
      assert_equal [["hello"], ["hello", "hi"], ["hello"], ["hello"], ["hello"], ["a"], [""]],
                   ["aGVsbG8=\naGk=".unpack("m"), "aGVsbG8=\naGk=".unpack("mm"), "aGVsbG8=".unpack("m0"), "aGVsbG8".unpack("m"), "aGVsbG8=YQ==".unpack("m"), "YQ".unpack("m"), "Y".unpack("m")]
      assert_equal [[0xD800, 0x110000, 0x7fffffff], [""], 3], # U round-trips; u's length byte is cut to the input
                   [[0xD800, 0x110000, 0x7fffffff].pack("U*").unpack("U*"), "#".unpack("u"), "$AAAA".unpack1("u").bytes.size]
    end

    def test_pack_errors
      e = assert_raises(TypeError) { ["a"].pack("C") }
      assert_equal "no implicit conversion of String into Integer", e.message
      e = assert_raises(TypeError) { [1].pack("a") }
      assert_equal "no implicit conversion of Integer into String", e.message
      e = assert_raises(TypeError) { [nil].pack("C") }
      assert_equal "no implicit conversion of nil into Integer", e.message
      e = assert_raises(TypeError) { ["x"].pack("e") }
      assert_equal "can't convert String into Float", e.message
      e = assert_raises(ArgumentError) { [1].pack("C3") }
      assert_equal "too few arguments", e.message
      e = assert_raises(RangeError) { [-1].pack("U") }
      assert_equal "pack(U): value out of range", e.message
      e = assert_raises(ArgumentError) { [-1].pack("w") }
      assert_equal "can't compress negative numbers", e.message
      e = assert_raises(ArgumentError) { [1].pack("X") }
      assert_equal "X outside of string", e.message
      e = assert_raises(ArgumentError) { [1].pack("y") }
      assert_equal "unknown pack directive 'y' in 'y'", e.message
      e = assert_raises(ArgumentError) { [1].pack("C_") }
      assert_equal "'_' allowed only after types sSiIlLqQjJ", e.message
    end

    def test_unpack_errors
      e = assert_raises(ArgumentError) { [0xff].pack("C").unpack("U") }
      assert_equal "malformed UTF-8 character", e.message
      e = assert_raises(ArgumentError) { [0xC3].pack("C").unpack("U") }
      assert_equal "malformed UTF-8 character (expected 2 bytes, given 1 bytes)", e.message
      e = assert_raises(ArgumentError) { [0xC0, 0x80].pack("C*").unpack("U") }
      assert_equal "redundant UTF-8 sequence", e.message
      e = assert_raises(ArgumentError) { "aGVsbG8".unpack("m0") }
      assert_equal "invalid base64", e.message
      e = assert_raises(ArgumentError) { "aGk=\n".unpack("m0") }
      assert_equal "invalid base64", e.message
      e = assert_raises(ArgumentError) { "abc".unpack("X") }
      assert_equal "X outside of string", e.message
      e = assert_raises(ArgumentError) { "abc".unpack("x4") }
      assert_equal "x outside of string", e.message
      e = assert_raises(ArgumentError) { "abc".unpack("@4") }
      assert_equal "@ outside of string", e.message
      e = assert_raises(ArgumentError) { "ab".unpack("a<") }
      assert_equal "'<' allowed only after types sSiIlLqQjJ", e.message
      e = assert_raises(ArgumentError) { "ab".unpack("y") }
      assert_equal "unknown unpack directive 'y' in 'y'", e.message
    end
  end

  # ruby/spec core/string gaps (#49): undump
  class StringRubySpecUndumpTest < Minitest::Test
    def test_undump
      bs = 92.chr
      u = bs + "u"
      assert_equal "a\né😀AA\"\\\#{", ('"a' + bs + "n" + u + "00E9" + u + "{1F600 41}" + bs + "x41" + bs + '"' + bs + bs + bs + '#{"').undump
      s = "tab\t" + "é" + "\x00" + bs + "e" + 27.chr
      assert_equal s, s.dump.undump
      errors = ["abc", '"a', '"' + bs + 'xZZ"', '"é"'].map do |bad|
        bad.undump
      rescue RuntimeError => e
        e.message
      end
      assert_equal ["invalid dumped string; not wrapped with '\"' nor '\"...\".force_encoding(\"...\")' form", "unterminated dumped string", "invalid hex escape", "non-ASCII character detected"], errors
      assert_equal "a" + bs + "q", ('"a' + bs + 'q"').undump
    end
  end

  class RegexpUnionTest < Minitest::Test
    def test_union
      assert_equal(/a\.b|(?i-mx:c+)/, Regexp.union("a.b", /c+/i))
      assert_equal(/x|y/, Regexp.union(["x", "y"]))
      assert_equal(/z/, Regexp.union(/z/))
      assert_equal 1, "x/y" =~ Regexp.union(*["/", nil].compact)
    end

    def test_freeze
      r = /a/.freeze
      assert r.frozen?
      assert_equal 1, r =~ "ba"
    end
  end

  class RegexpExtendedGroupTest < Minitest::Test
    def test_union_of_extended_interpolated
      ipv6 = Regexp.union(/(?:[0-9A-Fa-f]{1,4}:){7} [0-9A-Fa-f]{1,4}/x, /::1/x)
      auth = /\A (?<host> \[(?<address>#{ipv6})\] | (?<address>[a-z.]*?) ) (:(?<port>\d+))? \z/x
      m = auth.match("example.com:8080")
      assert_equal ["example.com", "8080"], [m&.[](:host), m&.[](:port)]
      assert_equal "[::1]", auth.match("[::1]:80")&.[](:host)
    end

    def test_inline_x_group
      assert_equal 0, /(?x: c d )e/ =~ "cde"
    end

    def test_noencoding_flag
      r = Regexp.new("^/a(.*)", Regexp::NOENCODING)
      assert_equal ["/^\\/a(.*)/n", 0], [r.inspect, r =~ "/abc"]
    end
  end

  class StringNewChompTest < Minitest::Test
    def test_string_new
      assert_equal ["", "x"], [String.new, String.new("x")]
    end

    def test_chomp_suffix
      assert_equal ["ab", "abc", "a"], ["abc".chomp("c"), "abc".chomp("x"), "a\n\n".chomp("")]
    end
  end

  class StringRegexpCommentTest < Minitest::Test
    def test_regexp_comment_group
      re = /a(?# the a)b # trailing
        c/x
      assert_equal [true, false, true], [re.match?("abc"), re.match?("ab c"), /x(?#y)z/.match?("xz")]
    end
  end

  # What rack's query parser and multipart parser call (decision 175).
  class StringRackTest < Minitest::Test
    def test_index_from
      assert_equal [3, nil, 3, 1, nil], ["a[b[c".index("[", 2), "a[b".index("[", 2), "a[b[".index("[", -1), "é[x".index("[", 1), "ab".index("b", 3)]
    end

    def test_aref_regexp
      head = "Content-Type: text/plain\r\n"
      assert_equal ["Content-Type: text/plain\r", "text/plain", nil], [head[/.*: .*/], head[/: (.*)\r/, 1], head[/nope/, 1]]
    end

    def test_split_regexp_limit
      assert_equal [["a", "b&c"], ["a", "b", "", ""], ["a", "b"], ["abc"], []],
                   ["a&b&c".split(/& */, 2), "a&b&&".split(/&/, -1), "a&b&&".split(/&/), "abc".split(/&/, 1), "".split(/&/, 3)]
    end
  end

  class StringRegexpTwinsTest < Minitest::Test
    def test_regexp_index_family
      s = "hello world"
      assert_equal [4, 7, 6, 7, nil, nil, 2, 3], [s.index(/o/), s.rindex(/o/), s.byteindex(/w/), s.byterindex(/o/),
                                                  s.index(/z/), s.rindex(/z/), "h\u00e9llo".index(/l/), "h\u00e9llo".byteindex(/l/)]
      assert_equal [["hell", "o ", "world"], ["hello w", "o", "rld"], ["hello world", "", ""], ["", "", "hello world"]],
                   [s.partition(/o\s?/), s.rpartition(/o/), s.partition(/z/), s.rpartition(/z/)]
    end

    # rindex and rpartition match with the whole String as context: the text before a start is real, not the start of the String
    def test_rindex_and_rpartition_see_the_text_before_the_start
      assert_equal [nil, 2, nil, 2, nil, 0, 3, nil, 1],
                   ["ab".rindex(/\bb/), "a b".rindex(/\bb/), "ab".rindex(/^b/), "a\nb".rindex(/^b/), "ab".rindex(/\Ab/),
                    "abab".rindex(/\Aab/), "abab".rindex(/(?<=a)b/), "abab".rindex(/(?<!a)b/), "aaa".rindex(/aa/)]
      assert_equal [3, 7, 6, 7, 1, 3, 4, 2, 0, 1, 1],
                   ["abc".rindex(/x*/), "héllo wörld".rindex(/ö/), "héllo wörld".rindex(/\bw/), "foo.bar.baz".rindex(/\./),
                    "ab".rindex(/\Bb/), "abc".rindex(/$/), "a\nb\n".rindex(/$/), "a\nb\n".rindex(/^/), "".rindex(/x*/),
                    "ab".rindex(/(?=b)/), "ab".rindex(/b/i)]
      assert_equal [["", "", "ab"], ["a ", "b", ""], ["a\n", "b", ""], ["aba", "b", ""], ["a", "aa", ""],
                    ["héllo w", "ör", "ld"], ["abc", "", ""], ["foo", ".", "bar"], ["ab", "ab", ""], ["", "", "ab"]],
                   ["ab".rpartition(/\bb/), "a b".rpartition(/\bb/), "a\nb".rpartition(/^b/), "abab".rpartition(/(?<=a)b/),
                    "aaa".rpartition(/aa/), "héllo wörld".rpartition(/ö./), "abc".rpartition(/x*/), "foo.bar".rpartition(/\./),
                    "abab".rpartition(/(a)(b)/), "ab".rpartition(/\Ab/)]
      assert_equal [5, nil], ["héllo wörld".byterindex(/o/), "ab".byterindex(/\bb/)]
    end

    def test_matchdata_offsets_by_group_name
      m = /(?<a>x)(?<b>y)?/.match("x")
      assert_equal [0, 1, [0, 1], [0, 1], nil], [m&.begin(:a), m&.end("a"), m&.offset(:a), m&.byteoffset("a"), m&.begin(:b)]
    end

    def test_matchdata_group_name_match
      m = /(?<a>x)(?<b>y)?/.match("x")
      assert_equal ["x", "x", 1, nil, nil], [m&.match(:a), m&.match("a"), m&.match_length(:a), m&.match(:b), m&.match_length("b")]
    end

    def test_matchdata_group_name_union
      md = /(?<a>x)(?<b>y)/.match("xy")
      s = [:b, 1][0]
      assert_equal [1, 2, [1, 2], 1, "y", "y"],
                   [md&.begin(s), md&.end(s), md&.offset(s), md&.match_length(s), md&.match(s), md&.[](s)]
      md2 = /(?<a>.)(.)(?<a>\d+)(\d)/.match("THX1138.")
      n = ["a", 1][0]
      assert_equal [3, 3, 3, "113"], [md2&.begin(n), md2&.begin("a"), md2&.match_length(n), md2&.match(n)]
    end

    def test_byteindex_offset_bytebegin_range_new
      m = /(l+)/.match("hello")
      assert_equal [3, 2, 2, 4, 1...3, [1, 2, 3]],
                   ["hello".byteindex("l", 3), "hello".byterindex("l", 2), m&.bytebegin(1), m&.byteend(0), Range.new(1, 3, true), Range.new(1, 3).to_a]
    end

    def test_format_positional_and_hex_float
      assert_equal ["b a", "0x1.8p+1|0X1.999999999999AP-4|+0x1p+0|  0x1.8p+0|0x1.00p+0|-0x1p-1|0x0p+0"],
                   [format("%2$s %1$s", "a", "b"), format("%a|%A|%+a|%10a|%.2a|%a|%a", 3.0, 0.1, 1.0, 1.5, 1.0, -0.5, 0.0)]
    end

    def test_format_negative_twos_complement
      assert_equal ["..f3c", "0x..f", "..7474", "..10110", "-c4", "..ffffff", "0", "0x0000ff", "      0xff", "NaN"],
                   [format("%x", -196), format("%#x", -1), format("%o", -196), format("%b", -10), format("%+x", -196),
                    format("%08x", -1), format("%#x", 0), format("%#08x", 255), format("%#10x", 255), format("%A", Float::NAN)]
    end

    def test_to_r_and_regexp_encoding
      assert_equal [Rational(1, 3), Rational(3, 4), Rational(-250, 1), Rational(3, 1), Rational(0, 1), Rational(3, 4)],
                   ["1/3".to_r, " 0.75".to_r, "-2.5e2".to_r, "3/".to_r, "abc".to_r, "1.5/2".to_r]
      assert_equal [Encoding::US_ASCII, Encoding::UTF_8], [/abc/.encoding, /\u00e9/.encoding]
    end

    def test_byteslice_range
      s = "hello"
      assert_equal ["el", "ello", "llo", "", nil], [s.byteslice(1..2), s.byteslice(1..), s.byteslice(-3..-1), s.byteslice(5..), s.byteslice(6..)]
    end

    def test_record_separator_chomp
      old = $/
      begin
        $/ = "x"
        a = "abx".chomp
        b = "ab\n".chomp
        $/ = nil
        c = "ab\n".chomp
        d = -> { $/ = "z" }.call
      ensure
        $/ = old
      end
      assert_equal "z", d
      assert_equal ["ab", "ab\n", "ab\n", "a"], [a, b, c, "a\n".chomp]
    end
  end

  # Regexp.last_match reads the frame's $~; English's $CHILD_STATUS is $? (decision 232).
  class StringLastMatchTest < Minitest::Test
    #: (String) -> String?
    def string_remote_path(u)
      return unless u =~ %r{github\.com/([^/]+)/(\w+)}

      "#{Regexp.last_match(1)}:#{Regexp.last_match(2)}:#{Regexp.last_match[0]}"
    end

    def test_last_match
      assert_equal ["home:brew:github.com/home/brew", nil], [string_remote_path("https://github.com/home/brew"), string_remote_path("x")]
      system("true")
      assert_equal [true, true], [$CHILD_STATUS.success?, $PROCESS_ID == $$]
    end
  end

  # String#scan with an interpolated pattern whose literal text has groups yields each match's groups (decision 241).
  class StringScanInterpolatedTest < Minitest::Test
    # \Z: the end, or before a final newline (decision 241); the match is the same, its text may hold that newline
    def test_upper_z_anchor
      tail = "b"
      assert_equal [true, true, false, true, "x"], ["ab\n".match?(/b\Z/), "ab".match?(/\Ab\Z|ab\Z/), "ab\n\n".match?(/b\Z/),
                                                    Regexp.new("a#{tail}" + %r{(?:/.*)?\Z}.source).match?("ab/c"), "x\n"[/\A(\w)\Z/, 1]]
    end

    # Lookaround, backreferences, atomic groups and \Z match on regexp2 (decision 242).
    def test_regexp2_constructs
      assert_equal ["/home/x", "~x", "wget", "1,234,567"],
                   ["~/x".sub(%r{^~(?=(?:/|$))}, "/home"), "~x".sub(%r{^~(?=(?:/|$))}, "/home"),
                    "wget@1.2".sub(/@[\d.]+(?=-full$|$)/, ""), "1234567".reverse.gsub(/(\d{3})(?=\d)/, '\1,').reverse]
      assert_equal [[["a"], ["b"]], "foo_bar", "xX"], ["aa bb".scan(/(\w)\1/), "foo_bar".gsub(/(?<!_)bar/, "X"), "xbar".gsub(/(?<!_)bar/, "X")]
      m = "ab\n".match(/b\Z/)
      assert_equal [1, "b", "\n", 3, 0, nil], ["ab\n" =~ /b\Z/, m[0], m.post_match, "café".match(/(?<=caf)é/).begin(0), "aab" =~ /(?>a+)b/, "aa" =~ /(?>a+)a/]
      src = %r{(?:/.*)?\Z}.source
      assert_equal [true, ["s a", "b"]], ["x/y".match?(Regexp.new("x" + src)), "s a and b".split(/ and (?![^(]*\))/)]
    end

    # $1 and $~ inside a sub/gsub block are that match (decision 241).
    def string_camel(name) = name.to_s.gsub(/(?:^|_)(.)/) { $1.upcase }

    def test_gsub_block_last_match
      assert_equal ["FooBar", "a2b4", "x<y>"],
                   [string_camel(:foo_bar), "a1b2".gsub(/\d/) { ($~[0].to_i * 2).to_s }, "xy".sub(/(y)/) { "<#{$1}>" }]
    end

    def test_scan_interpolated_groups
      suf = "p/"
      got = "/p/a1?t=x /p/a2?t=y".scan(%r{/#{suf}(a\d\?t=([^ ]+))}).to_h { |v, t| [t.to_s, v] }
      assert_equal({ "x" => "a1?t=x", "y" => "a2?t=y" }, got)
    end

    # the block form of a pattern with groups yields each match's groups (it asked for a blockless __scan_groups)
    # a character far into a long non-ASCII String, through its cached index (decision 483)
    def test_slice_long_non_ascii
      [4096, 4100, 4159].each do |len|
        s = (0...len).map { |i| (i % 7).zero? ? "é" : ((i % 26) + 97).chr }.join
        chars = s.chars
        [0, 1, 63, 64, 65, 127, 128, 129, 1000, 4031, 4032, 4095, len - 1, len, len + 1].each do |k|
          want = chars[k, 5]
          assert_equal [k, want && want.join], [k, s[k, 5]]
        end
        assert_equal chars[-3, 3].join, s[-3, 3]
        assert_equal chars[2000..2010].join, s[2000..2010]
        assert_equal chars[3000], s[3000]
        assert_equal len, s.length
      end
    end

    # s[i] and match(re, pos) far into a long non-ASCII String go through its cached index (decision 483)
    def test_match_p_from_a_position
      s = "ab cd é f"
      u = s #: untyped
      assert_equal [false, true, true, false], [s.match?(/\s/, 8), s.match?(/\s/, 7), s.match?(/\G\s/, 2), s.match?(/\G\s/, 3)]
      assert_equal [true, false, true, false], [/d/.match?(s, 4), /d/.match?(s, 5), s.match?(/f/, -1), s.match?(/é/, -1)]
      assert_equal [false, false, true], [s.match?(/a/, 99), s.match?(/a/, -99), u.match?(/é/, 6)]
      long = ("é" * 2000) + " x"
      assert_equal [true, false, true], [long.match?(/\G\s/, 2000), long.match?(/\G\s/, 1999), long.match?(/x/, 2001)]
      "zz" =~ /z/
      s.match?(/a/, 0)
      assert_equal "z", $~[0]
    end

    def test_index_and_match_pos_long_non_ascii
      [4096, 4100, 4159].each do |len|
        s = (0...len).map { |i| (i % 7).zero? ? "é" : ((i % 5).zero? ? " " : ((i % 26) + 97).chr) }.join
        u = s #: untyped
        chars = s.chars
        bin = s.b
        ks = [0, 1, 63, 64, 65, 127, 128, 129, 130, 1000, 4031, 4032, 4095, len - 1, len, len + 1, len + 500,
              -1, -2, -63, -64, -65, -128, -129, -1000, -len + 1, -len, -len - 1, -len - 500]
        ks.each do |k|
          in_range = k >= -len && k < len
          want = in_range ? chars[k] : nil
          assert_equal [k, want], [k, s[k]]
          assert_equal [k, want], [k, u[k]]
          pos = k.negative? ? k + len : k
          any = s.match(/\G./, k)
          assert_equal [k, in_range ? pos : nil, want], [k, any && any.begin(0), any && any[0]]
          space = s.match(/\G\s/, k)
          assert_equal [k, want == " " ? pos : nil], [k, space && space.begin(0)]
          dyn = u.match(/\G\s/, k)
          assert_equal [k, want == " " ? pos : nil], [k, dyn && dyn.begin(0)]
          later = s.match(/é/, k)
          assert_equal [k, k >= -len && k <= len ? chars[pos..].index("é")&.+(pos) : nil], [k, later && later.begin(0)]
          byte = bin[k]
          assert_equal [k, k >= -bin.bytesize && k < bin.bytesize ? s.getbyte(k) : nil], [k, byte && byte.getbyte(0)]
        end
        t = "#{s}ZZ#{s}ZQ"
        assert_equal [len, len, len, (2 * len) + 2], [t =~ /ZZ/, t.index(/ZZ/), t.rindex(/ZZ/), t.rindex(/Z/)]
      end
    end

    def test_scan_groups_block
      firsts = [] #: Array[String?]
      back = "a {{x}} {{y}}".scan(/\{\{(.*?)\}\}/) { |g| firsts << g.first }
      whole = [] #: Array[String]
      "a1 b2".scan(/[a-z]\d/) { |m| whole << m.to_s }
      assert_equal [%w[x y], "a {{x}} {{y}}", %w[a1 b2]], [firsts, back, whole]
    end
  end

  # String#[] of a Regexp (its match, or a capture group) or a String, typed and untyped (decision 254)
  class StringIndexPatternTest < Minitest::Test
    def test_index_regexp_and_string
      s = "wget-1.2.tar.gz"
      assert_equal [".tar.gz", "1", nil, "wg", nil], [s[/(\.tar\.(?:gz|bz2))\Z/, 1], s[/\d/], s[/zz/], s["wg"], s["zz"]]
      u = s #: untyped
      assert_equal [".tar.gz", "1", "w", "wge", "wg"], [u[/(\.tar\.(?:gz|bz2))\Z/, 1], u[/\d/], u[0], u[0, 3], u["wg"]]
      re = %r{\A(?<user>[\w-]+)/(?<repo>[\w-]+)/(?<name>[\w+.@-]+)\z}
      ref = "homebrew/core/wget"
      uref = ref #: untyped
      assert_equal ["wget", "core", "homebrew", "wget"], [ref[re, :name], ref[re, "repo"], ref[re, 1], uref[re, :name]]
    end
  end

  # #102: format's directive parser raises MRI's ArgumentErrors; %a, %c and %#o edge cases
  class StringFormatParseTest < Minitest::Test
    def string_format_error(fmt, *args)
      format(fmt, *args)
      nil
    rescue ArgumentError => e
      e.message
    end

    def test_format_argument_errors
      assert_equal ["value given twice - 1$", "width given twice", "width given twice", "precision given twice"],
                   [string_format_error("%1$1$s", 1), string_format_error("%**s", 1, 2, 3), string_format_error("%5*s", 1, 2), string_format_error("%.5.5s", 1)]
      assert_equal ["unnumbered(1) mixed with numbered", "numbered(1) after unnumbered(1)", "unnumbered(1) mixed with named", "named<a> after numbered"],
                   [string_format_error("%1$d %d", 1, 2), string_format_error("%d %1$d", 1, 2), string_format_error("%<a>s %d", { a: 1 }), string_format_error("%1$<a>s", { a: 1 })]
      assert_equal ["malformed format string - %$", "malformed format string - %*[0-9]", "malformed format string", "malformed format string - %q", "invalid format character - %", "malformed format string"],
                   [string_format_error("%0$s", 1), string_format_error("%5"), string_format_error("%-"), string_format_error("%q"), string_format_error("%-%"), string_format_error(" % ")]
      assert_equal ["invalid character", "too few arguments"], [string_format_error("%c", -1), string_format_error("%4$d", 1, 2, 3)]
    end

    def test_format_positional_star
      assert_equal ["       112", "112       ", "2", "x x", "ab", "    3.14"],
                   [format("%1$*2$d", 112, 10), format("%1$*2$d", 112, -10), format("%-2$d", 1, 2, 3), format("%1$s %1$s", "x", "y"), format("%.*s", 2, "abcd"), format("%*.*f", 8, 2, 3.14159)]
    end

    def test_format_hex_float_and_char
      assert_equal ["0x1.p+4", "0x000000000001.88p+7", "+0x00000000001.88p+7", "0x1.88p+7           ", "-0x01.8p+0"],
                   [format("%#a", 16.0), format("%020a", 196), format("%+020a", 196), format("%-020a", 196), format("%010a", -1.5)]
      assert_equal ["", "a", "    あ", "0", "    0"], [format("%c", ""), format("%.3c", "abc"), format("%5c", "あ"), format("%#.0o", 0), format("%#5.0o", 0)]
    end

    def test_format_missing_key
      e = nil #: KeyError?
      begin
        format("%<foo>s", { foooo: 1 })
      rescue KeyError => x
        e = x
      end
      assert_equal [:foo, { foooo: 1 }], [e&.key, e&.receiver]
    end

    def test_format_too_many_arguments_warns_when_verbose
      verbose = $VERBOSE
      err = $stderr
      buf = StringIO.new
      $stderr = buf
      $VERBOSE = true
      format("test", 1)
      format("%{a}", { a: 1, b: 2 })
      out = buf.string
      $stderr = err
      $VERBOSE = verbose
      assert_equal 1, out.scan(/too many arguments for format string/).size
    end
  end

  # #102: argument checks, chomp/split edge cases and \+ in a replacement, as MRI's
  class StringRubySpec102Test < Minitest::Test
    def test_argument_errors
      got = [-> { "abc".center(2, "") }, -> { "abc".ljust(9, "") }, -> { "abc".to_i(-1) }, -> { "abc".tr("z-a", "x") }, -> { "abc".count("z-a") }, -> { "abc".squeeze("z-a") }].map do |l|
        l.call
        "none"
      rescue ArgumentError => e
        e.message
      end
      tr = 'invalid range "z-a" in string transliteration'
      assert_equal ["zero width padding", "zero width padding", "invalid radix -1", tr, tr, tr], got
    end

    def test_chomp_and_split
      assert_equal ["abc\r\n", "abc\r", "abc\r", "abc"], ["abc\r\n\r\n".chomp("\n"), "abc\r\r".chomp("\n"), "abc\r".chomp(""), "abc\n\r\n".chomp("")]
      assert_equal [["1", "2 "], ["1", "2", ""], [""]], [" 1 2 ".split(" ", 2), " 1 2 ".split(" ", 4), "   ".split(" ", -1)]
      assert_equal [["h", "i", "!", ""], ["h", "i!"], ["h", "i", "!", ""]], ["hi!".split("", -1), "hi!".split("", 2), "hi!".split("", 4)]
    end

    def test_last_group_in_replacement
      assert_equal ["<e>llo", "hello", "h<>llo"], ["hello".sub(/(h)?(e)/, '<\+>'), "hello".gsub(/(l)|(o)/, '\+'), "hello".sub(/e/, '<\+>')]
    end

    # A String that is not valid UTF-8 is binary (decision 136): bytes are its characters (decision 324).
    def test_binary_string_bytes
      bin = "\x01\xe6\x01\x00\xff".b
      assert_equal [5, [230, 1], [255], [1, 230], 7], [bin.size, bin[1, 2].bytes, bin[4].bytes, bin[0..1].bytes, bin.ljust(7, "\x00").bytesize]
    end

    # chars, each_char, reverse and tr read the same bytes; a binary Regexp (/n) scans and replaces them (decision 324).
    def test_binary_string_chars_and_n_regexps
      bin = "\xff\xfeab".b
      assert_equal [[255], [254], [97], [98]], bin.chars.map(&:bytes)
      assert_equal [[255], [254], [97], [98]], bin.each_char.map(&:bytes)
      assert_equal [4, [98, 97, 254, 255]], [bin.each_char.size, bin.reverse.bytes]
      assert_equal [[255, 254, 88, 98], [255, 254, 98]], [bin.tr("a", "X").bytes, bin.delete("a").bytes]
      assert_equal [[[255]], "Xa", "[255]a"], ["\xffa".b.scan(/[\x80-\xff]/n).map(&:bytes), "\xffa".b.gsub(/\xff/n, "X"), "\xffa".b.sub(/\xff/n) { |m| m.bytes.inspect }]
      assert_equal [["a", "b"], true, 4], ["a\xffb".b.split(/\xff/n), "\xffa".b.start_with?(/\xff/n), bin.scan(/./).size]
      assert_equal [["h", "é", "x"], "xéh"], ["héx".chars, "héx".reverse]
    end

    # A binary String stays binary through a parameter, a return, an ivar and an Array when nothing else gets there (#150).
    class BinBox
      attr_accessor :late

      def initialize(s) = @s = s
      def size = @s.length
      def head = @s[0].length
      def late_size = @late.length
    end

    class BinMixedBox
      def initialize(s) = @s = s
      def size = @s.length
    end

    def bin_len(s) = s.length
    def bin_first(s) = s.byteslice(0, 2)
    def bin_made = "\u00e9".b
    def bin_or_text(flag) = flag ? "\u00e9" : "\u00e9".b
    def bin_rec(s, n) = n.zero? ? s.length : bin_rec(s, n - 1)
    def bin_kw(s:) = s.length
    def bin_push_text(list) = list.push("\u00e9")
    def bin_join(a, b) = a + b
    def bin_yield = yield("\u00e9".b)
    def bin_text_len(s) = s.length

    def test_binary_flavor_through_methods
      e = "\u00e9".b
      assert_equal [2, 2, 2], [bin_len(e), bin_first("\u00e9a".b).length, bin_made.length]
      assert_equal [1, 2, 2], [bin_or_text(true).length, bin_rec(e, 3), bin_kw(s: e)]
      assert_equal 4, bin_join(e, "\u00e9".b).length
      assert_equal 2, bin_yield { |s| s.length }
      assert_equal 1, bin_text_len("\u00e9")
    end

    def test_binary_flavor_through_ivars
      box = BinBox.new("\u00e9a".b)
      box.late = "\u00e9".b
      assert_equal [3, 1, 2], [box.size, box.head, box.late_size]
      assert_equal 1, BinMixedBox.new("\u00e9").size
    end

    def test_binary_flavor_through_arrays
      list = ["\u00e9".b, "\u00e9a".b]
      assert_equal [2, [2, 3]], [list[0].length, list.map { |s| s.length }]
      mixed = ["\u00e9".b]
      mixed << "\u00e9"
      assert_equal 1, mixed[1].length
      passed = ["\u00e9".b]
      bin_push_text(passed)
      assert_equal 1, passed[1].length
      nested = [["\u00e9".b], ["\u00e9"]]
      assert_equal 1, nested[1][0].length
    end

    # An alias retagged in place is text under both names.
    def test_binary_flavor_retagged_alias
      x = "\u00e9".b
      y = x
      y.force_encoding("UTF-8")
      assert_equal [1, 1], [x.length, y.length]
    end

    # A String known binary at compile time matches bytes even when they are valid UTF-8 (decision 352).
    def test_binary_flavor_regexp_matching
      s = "é".b
      assert_equal [0, 1, true, 0], ["\xff".b =~ /./, s =~ /\xa9/n, s.match?(/\xc3/n), /./ =~ s]
      m = s.match(/(.)(.)/)
      assert_equal [[195], [169]], [m[1].bytes, m[2].bytes]
      t = "é".force_encoding("BINARY")
      u = "é".force_encoding(Encoding::ASCII_8BIT)
      assert_equal [1, 1, 1], [t =~ /\xa9/n, u =~ /\xa9/n, s.dup =~ /\xa9/n]
      a = s
      b = a
      assert_equal [1, false], [b =~ /\xa9/n, b.match?(/\A.\z/)]
      arm = case s
            when /\xa9/n then :bin
            else :text
            end
      assert_equal :bin, arm
      assert_equal [0, true], ["é" =~ /./, "é".match?(/\A.\z/)]
    end

    def test_binary_flavor_characters
      s = "é".b
      assert_equal [2, 2, 195, Encoding::ASCII_8BIT, true], [s.size, s.length, s.ord, s.encoding, s.valid_encoding?]
      assert_equal "\"\\xC3\\xA9\"", s.inspect
      assert_equal [[195], [169], [195], nil], [s[0].bytes, s[1, 1].bytes, s[0..0].bytes, s[5]]
      assert_equal [[[195], [169]], [169, 195]], [s.chars.map(&:bytes), s.reverse.bytes]
      k = 0
      s.each_char { |_c| k += 1 }
      assert_equal [2, 2], [k, s.each_char.to_a.size]
      w = "aé".b
      assert_equal [2, 0, 1], [w.index("\xa9".b), w.rindex("a"), w.index("é".b)]
      assert_equal [1, Encoding::UTF_8, "\"é\""], ["é".size, "é".encoding, "é".inspect]
    end

    def test_binary_flavor_scan_sub_split
      assert_equal "%C3%A9", "é".b.gsub(/[^a-z]/) { |m| "%%%02X" % m.ord }
      assert_equal [[97, 49, 169], [49]], ["aé".b.sub(/[^a-z]/) { |m| m.size.to_s }.bytes, "x".b.gsub("x") { |m| m.size.to_s }.bytes]
      s = "é b".b
      assert_equal [3, 2, 4, [2, 1]], [s.scan(/[^ ]/).size, s.scan(/(.)(.)/).size, s.split(//).size, s.split(/ /).map(&:bytesize)]
      assert_equal [[195, 88, 32, 98], [169, 32, 98]], [s.gsub(/\xa9/n, "X").bytes, s.sub(/./, "").bytes]
      t = "éa".b
      assert_equal [[195, 88, 97], [195, 169], 1, [195, 169, 42]], [t.tr("\xa9".b, "X").bytes, t.delete("a").bytes, t.count("a"), t.tr("a-z", "*").bytes]
      assert_equal ["ea", "héo", 3], ["éa".tr("é", "e"), "héllo".delete("l"), "héllo".count("lo")]
    end

    def test_binary_flavor_binread_round_trip
      path = File.join(Dir.tmpdir, "rugaroo_string_binread_#{Process.pid}.bin")
      File.write(path, "é!")
      data = File.binread(path)
      File.delete(path)
      assert_equal ["c3a921", 3, "%C3%A9!"], [data.unpack1("H*"), data.size, data.gsub(/[^!]/) { |m| "%%%02X" % m.ord }]
    end

    def test_binary_flavor_producers
      s = "é".b
      assert_equal [3, 4, 4, 4], [(s + "!").size, (s + s).size, (s * 2).size, ("é".b + "é".b).size]
      assert_equal [32, 32], [Digest::SHA256.digest("a").size, Digest::SHA256.new.update("a").digest.size]
      assert_equal [Encoding::ASCII_8BIT] * 3, [Marshal.dump("é").encoding, SecureRandom.random_bytes(4).encoding, Random.new(1).bytes(3).encoding]
      assert_equal [Encoding::ASCII_8BIT, 2], [Zlib::Deflate.deflate("aaaa").encoding, StringIO.new("é").read(2).size]
      u = "é!".b.unpack1("a*")
      assert_equal [Encoding::ASCII_8BIT, 3, 2, 2, 1], [u.encoding, u.length, "é".unpack1("A*", offset: 0).size, "w6k=".unpack1("m").length, "é".unpack1("a*", offset: 1).size]
      assert_equal [Encoding::ASCII_8BIT, 97], ["é".unpack1("Z*").encoding, "ab".unpack1("C")]
    end

    def test_binary_flavor_review_cases
      s = "é".b
      s.force_encoding("UTF-8")
      assert_equal 1, s.size
      assert_equal [[49, 57, 53, 44, 49, 54, 57, 44], 2], [string_bin_lm_gsub.bytes, string_bin_lm_index]
      path = File.join(Dir.tmpdir, "rugaroo_string_read_#{Process.pid}.txt")
      File.write(path, "héllo")
      sizes = File.open(path) { |f| [f.read(nil).size] } + File.open(path) { |f| [f.read(3).size] }
      File.delete(path)
      assert_equal [5, 3], sizes
      assert_equal [1, [120, 121, 33]], ["é!".b.count("\xa9".b), "é!".b.tr("é".b, "xy").bytes]
      n = 0
      "é".b.scan(/./) { |_c| n += 1 }
      assert_equal [[169], 2, 2, 3], ["aé".b[/\xa9/n].bytes, n, "aé".b.index(/\xa9/n), "aéa".b.rindex(/a/)]
      assert_equal [2, 2, 3, 2, 1], ["é\\u".b =~ /\\u/, "é\\xA0".b =~ /\\xA0/, string_bin_split("\xff\xc3\xa9".b), "é".b.split("").size, "é".split("").size]
    end

    def test_binary_flavor_statement_and_offsets
      m = "éa".b.match(/a/)
      assert_equal [2, 3, [2, 3], [2, 3], 2, 1, [2, 3]], [m.begin(0), m.end(0), m.offset(0), m.byteoffset(0), m.pre_match.size, "éa".match(/a/).begin(0), string_bin_lm_offsets]
      s = "é".dup
      s.force_encoding("BINARY")
      assert_equal [2, 1, Encoding::ASCII_8BIT], [s.size, s =~ /\xa9/n, s.encoding]
      t = "é".dup
      t.force_encoding(Encoding::ASCII_8BIT)
      t.force_encoding("UTF-8")
      u = "é".dup
      u.force_encoding("BINARY") if u.size > 5
      assert_equal [1, 1], [t.size, u.size]
    end

    def test_binary_flavor_utf8_regexp_raises
      errors = [-> { "é".b =~ /é/ }, -> { "é".b.gsub(/\u00e9/, "x") }, -> { "é".b.scan(/\xc3\xa9/) }].map do |f|
        f.call
        nil
      rescue Encoding::CompatibilityError => e
        e.class
      end
      assert_equal [Encoding::CompatibilityError] * 3, errors
      assert_equal [nil, 1, 0, ["a", "é"]], ["ab".b =~ /é/, "é".b =~ /\xa9/n, "é" =~ /[\xc3\xa9]/, "aé".scan(/\xc3\xa9|a/)]
    end
  end
end

module StringTests
  # `s += x` may extend s's buffer in place; no other String over it changes (decision 332).
  class StringAppendInPlaceTest < Minitest::Test
    def test_prefixes_keep_their_bytes
      base = "x" * 70
      a = base + "1"
      b = a + "2"
      c = a + "3"
      d = b + "4"
      assert_equal ["x12", "x13", "124"], [b[-3, 3], c[-3, 3], d[-3, 3]]
      refute a.equal?(b)
      acc = ""
      2000.times { |i| acc += "row #{i}," }
      assert_equal 16890, acc.size
      assert_equal "1999,", acc[-5, 5]
    end

    def test_slice_by_characters
      s = "héllo wörld"
      assert_equal ["hél", "llo wörld", "", nil, "rl", "h", nil], [s[0, 3], s[2, 100], s[11, 2], s[12, 1], s[-3, 2], s[-11, 1], s[-12, 1]]
    end
  end
end

module StringTests
  # String#inspect and Symbol#inspect take a byte-scan fast path; the expectations are MRI's own output.
  class StringInspectScanTest < Minitest::Test
    def test_string_inspect_escapes
      strs = ["", "plain ascii", "a\"b", "back\\slash", "#", "#x", "a#", "\#{x}", "\#$x", "\#@x", "#\#{x}", "#\\\#{x}", "\#$", "\#@", "#\#{", "tab\t", "nl\n", "\e", "\u007F", "é", "日本", "a\u0000b", "­", "😀", "\u2028", "a\xFFb", "cr\r\f\v\a\b", "~ ok", "#\#$z"] #: Array[String]
      assert_equal ["\"\"", "\"plain ascii\"", "\"a\\\"b\"", "\"back\\\\slash\"", "\"#\"", "\"#x\"", "\"a#\"", "\"\\\#{x}\"", "\"\\\#$x\"", "\"\\\#@x\"", "\"#\\\#{x}\"", "\"#\\\\\\\#{x}\"", "\"\\\#$\"", "\"\\\#@\"", "\"#\\\#{\"", "\"tab\\t\"", "\"nl\\n\"", "\"\\e\"", "\"\\u007F\"", "\"é\"", "\"日本\"", "\"a\\u0000b\"", "\"­\"", "\"😀\"", "\"\\u2028\"", "\"a\\xFFb\"", "\"cr\\r\\f\\v\\a\\b\"", "\"~ ok\"", "\"#\\\#$z\""], strs.map(&:inspect)
    end

    def test_symbol_inspect_by_scanner
      syms = ["foo bar", "a?", "a!", "a=", "a?=", "a=?", "a!?", "[]=", "[]", "[]==", "9a", "a9", "+", "-", "a-b", "é", "éa?", "日本", "日本?", "$", "$a", "$-w", "$-", "$-é", "$-éé", "$1", "$10", "$01", "$0", "$~", "$~~", "@", "@@", "@@@a", "@a", "@@a", "@9", "@a?", "**", "<=>", "===", "!=", "+@", "-@", "*@", "`", "$`", "A", "_", "_9", "$_", "", "a b", "a\nb", "a\"b", "a#b", "#", "?", "=", "==", "=~", "!", "!~", "<<", ">=", "a.b", "nil", "self"] #: Array[String]
      assert_equal [":\"foo bar\"", ":a?", ":a!", ":a=", ":\"a?=\"", ":\"a=?\"", ":\"a!?\"", ":[]=", ":[]", ":\"[]==\"", ":\"9a\"", ":a9", ":+", ":-", ":\"a-b\"", ":é", ":éa?", ":日本", ":日本?", ":\"$\"", ":$a", ":$-w", ":\"$-\"", ":$-é", ":\"$-éé\"", ":$1", ":$10", ":\"$01\"", ":$0", ":$~", ":\"$~~\"", ":\"@\"", ":\"@@\"", ":\"@@@a\"", ":@a", ":@@a", ":\"@9\"", ":\"@a?\"", ":**", ":<=>", ":===", ":!=", ":+@", ":-@", ":\"*@\"", ":`", ":$`", ":A", ":_", ":_9", ":$_", ":\"\"", ":\"a b\"", ":\"a\\nb\"", ":\"a\\\"b\"", ":\"a#b\"", ":\"#\"", ":\"?\"", ":\"=\"", ":==", ":=~", ":!", ":!~", ":<<", ":>=", ":\"a.b\"", ":nil", ":self"], syms.map { |s| s.to_sym.inspect }
    end
  end
end

module StringTests
  # The 0 flag pads numbers with zeros; %s, %p and %c ignore it and pad with spaces.
  class FormatZeroFlagTest < Minitest::Test
    def test_zero_flag_is_ignored_for_non_numeric_directives
      assert_equal "   ab", format("%05s", "ab")
      assert_equal "   :a", format("%05p", :a)
      assert_equal "    x", format("%05c", "x")
      assert_equal "ab   |", format("%-05s|", "ab")
      assert_equal "   ab", format("%+05s", "ab")
      assert_equal "    x", format("%05.1s", "xyz")
      assert_equal "00042", format("%05d", 42)
    end
  end

  # format's flag-free %d/%s/%f with width and precision skip fmt; each row is [format, argument, MRI's result].
  class FormatFastPathTest < Minitest::Test
    def test_flag_free_directives_match_mri
      rows = [
        ["%d", 42, "42"],
        ["%d", -42, "-42"],
        ["%5d", 42, "   42"],
        ["%5d", -42, "  -42"],
        ["%2d", 12345, "12345"],
        ["%i", 7, "7"],
        ["%u", 7, "7"],
        ["%d", 3.99, "3"],
        ["%d", "12", "12"],
        ["%1d", 0, "0"],
        ["%s", "ab", "ab"],
        ["%5s", "ab", "   ab"],
        ["%2s", "abcdef", "abcdef"],
        ["%5s", "é日", "   é日"],
        ["%s", :sym, "sym"],
        ["%s", nil, ""],
        ["%4s", 12, "  12"],
        ["%s", 1.5, "1.5"],
        ["%s", [1, "a"], "[1, \"a\"]"],
        ["%f", 1.5, "1.500000"],
        ["%.2f", 3.14159, "3.14"],
        ["%.0f", 2.5, "2"],
        ["%.0f", 3.5, "4"],
        ["%.1f", 0.05, "0.1"],
        ["%8.3f", -3.14159, "  -3.142"],
        ["%.2f", -0.0, "-0.00"],
        ["%.2f", 7, "7.00"],
        ["%.3f", "2.5", "2.500"],
        ["%f", Float::INFINITY, "Inf"],
        ["%8.2f", -Float::INFINITY, "    -Inf"],
        ["%.2f", Float::NAN, "NaN"],
        ["%10.2f", Float::NAN, "       NaN"],
        ["%.2f", 1.0e+20, "100000000000000000000.00"],
        ["%.10f", 0.3333333333333333, "0.3333333333"],
        ["%.20f", 0.1, "0.10000000000000000555"],
        ["%05d", 42, "00042"],
        ["%-5d|", 42, "42   |"],
        ["%+d", 42, "+42"],
        ["% d", 42, " 42"],
        ["%05.1f", 2.5, "002.5"],
        ["%-8.2f|", 2.5, "2.50    |"],
        ["%+.2f", 2.5, "+2.50"],
        ["%.3d", 5, "005"],
        ["%.3s", "abcdef", "abc"],
        ["%-5s|", "ab", "ab   |"],
        ["%x", 255, "ff"],
        ["%8.3x", 255, "     0ff"],
      ] #: Array[Array[untyped]]
      assert_equal rows.map { |r| r[2] }, rows.map { |r| format(String(r[0]), r[1]) }
      assert_equal ["1:ab", "<s|7>", "{a: 1}"], [format("%d:%s", 1, "ab"), format("<%{a}|%<b>d>", a: "s", b: 7), format("%s", { a: 1 })]
    end
  end
end

module StringTests
  # String#[], #index and #rindex return their String? / Integer? from out-of-line helpers so the method inlines
  # (decision 349); characters are walked, not converted to a rune array. Edge cases against MRI.
  class StringIndexEdgeTest < Minitest::Test
    def test_char_and_substring
      s = "héllo, 日本"
      assert_equal ["h", "é", "本", "日", nil, nil, "h"], [s[0], s[1], s[-1], s[-2], s[9], s[-10], s[-9]]
      assert_equal ["hé", "llo", "", nil, "日本", "本"], [s[0, 2], s[2, 3], s[9, 1], s[10, 1], s[7, 5], s[-1, 3]]
      assert_nil s[0, -1]
      assert_equal ["éll", "héllo", ", 日本", "日", "", nil], [s[1..3], s[..4], s[5..], s[-2...-1], s[9..], s[10..]]
      e = ""
      assert_equal ["", nil, "", nil], [e[0..], e[0], e[0, 1], e[1, 1]]
    end

    def test_binary_strings
      b = "\xffab\xfe"
      assert_equal ["\xFF".b, "a", "\xFE".b, nil], [b[0].b, b[1], b[-1].b, b[4]]
      assert_equal "ab", b[1, 2]
      assert_equal "ab", b[1..2]
    end

    def test_index_and_rindex
      s = "日本の日本"
      assert_equal [0, 3, 2, nil], [s.index("日"), s.rindex("日"), s.index("の"), s.index("x")]
      assert_equal [0, 5, 0], ["abc".index(""), "abcde".rindex(""), "".index("")]
    end
  end
end

module StringTests
  class StringCoreGapsTest < Minitest::Test
    def test_tr_s
      assert_equal ["hero", "ifmp", "*e*o", "x"], ["hello".tr_s("l", "r"), "hello".tr_s("a-y", "b-z"), "hello".tr_s("^aeiou", "*"), "this".tr_s("this", "x")]
      assert_equal ["helo", "h-o", "cc", "bbb"], ["hello".tr_s("l", "l"), "hello".tr_s("el", "-"), "aabbcc".tr_s("ab", ""), "aabb".tr_s("a", "b")]
    end

    def test_rindex_with_pos
      assert_equal [0, nil, 2], ["blablabla".rindex("bl", 0), "hello".rindex("lo", 0), "ありがりがとう".rindex("が", 3)]
      assert_equal [3, nil, 5, 3, 4], ["hello".rindex("l", -2), "hello".rindex("l", -10), "hello".rindex("", 10), "hello".rindex("", 3), "hello".rindex("o", 100)]
    end

    def test_case_options
      assert_equal ["AßET", "Arço", "AbC", "ÄBÇ", "ÄbÇ"], ["aßet".upcase(:ascii), "garçon"[1...-1].to_s.capitalize(:ascii), "aBc".swapcase(:ascii), "ÄbÇ".swapcase(:ascii), "ÄBÇ".downcase(:ascii)]
      assert_equal ["İ", "ı", "i", "I", "İı", "İjk"], ["i".upcase(:turkic), "I".downcase(:turkic), "İ".downcase(:turkic), "ı".upcase(:turkic), "iI".swapcase(:turkic), "ijk".capitalize(:turkic)]
      assert_equal ["SS", "äb", "ss"], ["ß".upcase(:lithuanian), "ÄB".downcase(:fold), "ß".downcase(:fold)]
      assert_equal ArgumentError, (begin; "a".upcase(:fold); rescue ArgumentError => e; e.class; end)
      assert_equal ArgumentError, (begin; "a".swapcase(:bogus); rescue ArgumentError => e; e.class; end)
    end
  end
end

module StringTests
  # decision 365: String.new with no argument and pack with a literal format and no U are BINARY
  class StringBinaryProducersTest < Minitest::Test
    def test_binary_producers
      assert_equal Encoding::BINARY, String.new.encoding
      assert_equal Encoding::UTF_8, String.new("x").encoding
      assert_equal Encoding::BINARY, ["1"].pack("b").encoding
      assert_equal Encoding::UTF_8, [97].pack("U").encoding
    end
  end

  # A literal format string compiles to appends (decision 377); each check pairs it with the run-time path on the same values.
  class StringCompiledFormatTest < Minitest::Test
    def test_integers
      dyn = "%d|%5d|%-5d|%05d|%-05d|%x|%X|%5x|%05x|%-6x|%+d|% d|%o|%i|%u"
      [0, 7, -7, 42, -255, 100_000, -1, 9_223_372_036_854_775_807].each do |i|
        assert_equal format(dyn, i, i, i, i, i, i, i, i, i, i, i, i, i, i, i),
                     format("%d|%5d|%-5d|%05d|%-05d|%x|%X|%5x|%05x|%-6x|%+d|% d|%o|%i|%u", i, i, i, i, i, i, i, i, i, i, i, i, i, i, i)
        assert_equal format("[%s] [%8s]", i, i), "[%s] [%8s]" % [i, i]
        assert_equal format(dyn.split("|").first || "", i), "%d" % i
      end
    end

    def test_floats
      dyn = "%f|%.2f|%8.3f|%-8.3f|%08.3f|%.0f|%+.1f|% .1f|%e|%g|%10.4f"
      [0.0, -0.0, 1.5, -1.5, 3.14159, 1e20, -2.5e-7, 0.125, Float::INFINITY, -Float::INFINITY, Float::NAN].each do |f|
        assert_equal format(dyn, f, f, f, f, f, f, f, f, f, f, f), format("%f|%.2f|%8.3f|%-8.3f|%08.3f|%.0f|%+.1f|% .1f|%e|%g|%10.4f", f, f, f, f, f, f, f, f, f, f, f)
      end
      assert_equal "+NaN| NaN| +Inf|-Inf  ", format("%+f|% f|%+5f|%-6f", Float::NAN, Float::NAN, Float::INFINITY, -Float::INFINITY)
    end

    def test_strings
      dyn = "[%s][%5s][%-5s][%.2s][%05s][%p]"
      ["", "a", "héllo", "toolongstring", "日本"].each do |s|
        assert_equal format(dyn, s, s, s, s, s, s), format("[%s][%5s][%-5s][%.2s][%05s][%p]", s, s, s, s, s, s)
      end
      assert_equal "sym|      |nil", format("%s|%-6s|%p", :sym, nil, nil)
      assert_equal "100% done", format("100%% %s", "done")
      assert_equal "a and b", "%s and %s" % ["a", "b"]
    end

    def test_arguments_evaluate_in_order_first
      x = 0
      assert_equal "1 11 111", format("%d %d %d", (x += 1), (x += 10), (x += 100))
      assert_equal "05|n12     |   1.714|c\n", format("%02d|%-8s|%8.3f|%x\n", 5, "n#{12 % 97}", 12 / 7.0, 12)
    end
  end

  # `a + b + c` of Strings is one concatenation (decision 377): MRI's order, a new String, a long left side extended.
  class StringConcatChainTest < Minitest::Test
    def test_order_and_identity
      log = [] #: Array[String]
      r = (log << "1"; "x") + (log << "2"; "y") + (log << "3"; "z")
      assert_equal "xyz", r
      assert_equal %w[1 2 3], log
      a = "a"
      e = ""
      refute (e + a + e).equal?(a)
      refute (e + e + e).equal?(e)
      assert_equal "", e + e + e
      f = "frozen".freeze
      refute (f + e + e).frozen?
    end

    def test_long_left_side_in_a_loop
      s = ""
      2000.times { |i| s = s + "ab" + i.to_s }
      assert_equal 10_890, s.size
      assert_equal "ab0ab1ab2ab3", s[0, 12]
      long = "L" * 100
      z = long + "-" + "tail"
      assert_equal 105, z.size
      assert_equal "L" * 100, long
    end

    def test_case_mapping_is_a_new_string
      t = "Same"
      refute t.capitalize.equal?(t)
      refute "A".capitalize.equal?("A")
      assert_equal "olleh", "hello".reverse
      assert_equal "Hello world", "hELLO WORLD".capitalize
    end
  end

  # Case maps (full swapcase, binary Strings), interpolation identity and MRI's float digits (decision 379).
  class StringMRIQuirksTest < Minitest::Test
    def test_swapcase_full_mapping
      assert_equal "SSTRASSE", "ßtraße".swapcase
      assert_equal "dŽ lJ", "ǅ ǈ".swapcase
      assert_equal "ʼN FFI i̇", "ŉ ﬃ İ".swapcase
      assert_equal "ⅰⅱ ⓐⓑ Ⅰ", "ⅠⅡ ⒶⒷ ⅰ".swapcase
      assert_equal "ἀΙ", "ᾈ".swapcase
      assert_equal "σασ aBc", "ΣΑΣ AbC".swapcase
    end

    def test_binary_case_maps_keep_bytes
      b = "abc\xff\xc3\xa9".b
      assert_equal "ABC\xFF\xC3\xA9".b.bytes, b.upcase.bytes
      assert_equal "abc\xFF\xC3\xA9".b.bytes, b.downcase.bytes
      assert_equal "Abc\xFF\xC3\xA9".b.bytes, b.capitalize.bytes
      assert_equal "ABC\xFF\xC3\xA9".b.bytes, b.swapcase.bytes
      assert_equal "\xFFabc".b.bytes, "\xffABC".b.capitalize.bytes
    end

    def test_interpolation_is_a_new_string
      a = "x".freeze
      e = ""
      s = "#{a}#{e}"
      refute s.frozen?
      refute s.equal?(a)
      refute "#{e}#{a}#{e}".equal?(a)
      refute "lit#{e}".equal?("lit#{e}")
      assert_equal "ab", "a#{e}b"
    end

    def test_float_digits_as_mri
      assert_equal %w[2.68 1.00 1.02 1.04 1.12 8.34 0.12 2.50], [2.675, 1.005, 1.015, 1.035, 1.115, 8.345, 0.125, 2.5].map { |f| "%.2f" % f }
      assert_equal "0.2 0.2 0.4", format("%.1f %.1f %.1f", 0.15, 0.25, 0.35)
      assert_equal "2 2 0", format("%.0f %.0f %.0f", 1.5, 2.5, 0.5)
      assert_equal "2.68e+00|609.830|6.1e+02", format("%.2e|%g|%.2g", 2.675, 609.8305, 609.8305)
      fmt = "%08.3f|%+.2f|% .1e|%#.0f|%-9.2g|"
      assert_equal "0002.675|+2.68| 2.7e+00|3.|2.7      |", format(fmt, 2.675, 2.675, 2.675, 2.675, 2.675)
    end
  end

  # decision 382: `<<` and `concat` on a local nothing else holds
  class StringAppendTest < Minitest::Test
    #: (Integer) -> String
    def build(n)
      s = +""
      i = 0
      while i < n
        s << "ab" << i.to_s
        i += 1
      end
      s
    end

    def test_loop_build_and_return
      assert_equal "ab0ab1ab2", build(3)
      big = build(500)
      assert_equal 2_390, big.size
      assert_equal "ab499", big[-5, 5]
    end

    def test_chain_appends_in_order
      s = +"x"
      s << "ab" << s.size.to_s
      assert_equal "xab3", s.dup
      s.concat("1", "2", s.size.to_s)
      assert_equal "xab3124", s
    end

    def test_snapshots_keep_their_bytes
      s = "q" * 70
      t = s.dup
      head = s[0, 3]
      copy = "#{s}"
      plus = s + ""
      s << "Z"
      assert_equal 71, s.size
      assert_equal 70, t.size
      assert_equal "qqq", head
      assert_equal 70, copy.size
      assert_equal 70, plus.size
      assert s.end_with?("qZ")
    end

    def test_block_appends_and_later_use
      out = +"<ul>"
      %w[a b c].each_with_index { |w, i| out << "<li>" << w << i.to_s << "</li>" }
      out << "</ul>"
      kept = [out]
      assert_equal "<ul><li>a0</li><li>b1</li><li>c2</li></ul>", kept.first
      words = %w[x y].map do |w|
        b = String.new
        b << w << "!"
        b
      end
      assert_equal ["x!", "y!"], words
    end

    def test_reassigned_fresh
      s = +"a"
      s << "b"
      assert_equal "ab", s.dup
      s = "c" * 2
      s << "d"
      assert_equal "ccd", s.dup
      s += "e"
      s << "f"
      assert_equal "ccdef", s
    end

    def test_nil_argument_raises_type_error
      s = +"a"
      words = ["b"] #: Array[String]
      raised = false
      begin
        s << words[5]
      rescue TypeError
        raised = true
      end
      assert raised
      assert_equal "a", s.dup
    end

    # concat with no arguments appends nothing and returns the receiver; asking the proof about that value once recursed
    # through the type probe until the compiler's stack overflowed (decision 382)
    def test_concat_without_arguments_returns_self
      str = +"hello"
      assert str.concat.equal?(str)
      assert_equal "hello", str.concat
    end
  end
  # decision 382: `s += x` and `s = s + x` on a proven local append into its buffer; an aliased one stays String#+
  class StringPlusAppendTest < Minitest::Test
    #: (String) -> String
    def render(t)
      out = ""
      i = 0
      while i < t.length
        out += t[i].to_s
        out = out + "."
        i += 1
      end
      out
    end

    def test_loop_build
      assert_equal "a.b.c.", render("abc")
      big = render("xy" * 100)
      assert_equal 400, big.size
      assert_equal "x.y.", big[-4, 4]
    end

    def test_alias_before_append_keeps_old
      s = "ab"
      t = s
      s += "c"
      s = s + "d"
      assert_equal "ab", t
      assert_equal "abcd", s
      refute t.equal?(s)
    end

    def test_empty_append_is_a_new_string
      s = "ab"
      t = s
      s += ""
      assert_equal "ab", s
      refute t.equal?(s)
    end

    def test_snapshots_in_loop
      s = "q" * 70
      snaps = [] #: Array[String]
      3.times do |i|
        snaps << s
        s += i.to_s
      end
      assert_equal ["q" * 70, "q" * 70 + "0", "q" * 70 + "01"], snaps
      assert_equal "q" * 70 + "012", s
    end

    def test_alias_after_loop_then_append
      s = +""
      5.times { |i| s += i.to_s * 20 }
      t = s
      s += "z"
      assert_equal 100, t.size
      assert_equal 101, s.size
      assert_equal "z", s[-1]
    end

    def test_block_local_builder
      got = %w[a bb].map do |w|
        x = "<"
        x += w
        x = x + ">"
        x
      end
      assert_equal ["<a>", "<bb>"], got
    end

    def test_lambda_keeps_plus
      s = "x"
      add = -> { s += "y" }
      add.call
      add.call
      assert_equal "xyy", s
    end

    def test_self_argument_and_shovel
      s = +"ab"
      s << "!"
      s = s + s
      s = s + s
      assert_equal "ab!ab!ab!ab!", s
      u = "cd"
      u += u
      u += u
      assert_equal "cdcdcdcd", u
    end

    def test_value_of_plus_used
      s = "a"
      t = (s += "b")
      s += "c"
      assert_equal "ab", t
      assert_equal "abc", s
    end
  end

  class SetbyteGrid
    attr_reader :cells #: String
    attr_reader :size #: Integer

    #: (Integer) -> void
    def initialize(n)
      @cells = "." * n
      i = 0
      while i < n
        @cells.setbyte(i, 35) if i.even?
        i += 1
      end
      @size = @cells.bytesize
    end
  end

  class StringSetbyteTest < Minitest::Test
    #: (String, String) -> String
    def xor(a, b)
      out = a.dup
      i = 0
      while i < out.bytesize
        out.setbyte(i, (a.getbyte(i) || 0) ^ (b.getbyte(i) || 0))
        i += 1
      end
      out
    end

    def test_xor_leaves_its_source
      a = "hello"
      b = "WORLD"
      x = xor(a, b)
      assert_equal "hello", a
      assert_equal [63, 42, 62, 32, 43], x.bytes
      assert_equal "hello", xor(x, b)
    end

    def test_masks_and_returns_the_argument
      s = +"abc"
      r = s.setbyte(0, 300)
      assert_equal 300, r
      s.setbyte(-1, 65)
      assert_equal ",bA", s
    end

    def test_index_error
      s = +"ab"
      e = assert_raises(IndexError) { s.setbyte(2, 1) }
      assert_equal "index 2 out of string", e.message
      e = assert_raises(IndexError) { s.setbyte(-3, 1) }
      assert_equal "index -3 out of string", e.message
      assert_equal "ab", s
    end

    def test_copy_before_first_write_and_after_last
      t = "xyz"
      s = t.dup
      4.times { |i| s.setbyte(i % 3, 97 + i) }
      head = s[0, 2]
      assert_equal "xyz", t
      assert_equal "dbc", s
      assert_equal "db", head
    end

    def test_mixed_with_append
      s = +"ab"
      s << "cd"
      s.setbyte(1, 66)
      s << "e"
      assert_equal "aBcde", s
    end

    def test_ivar_built_in_initialize
      g = SetbyteGrid.new(5)
      h = SetbyteGrid.new(3)
      assert_equal "#.#.#", g.cells
      assert_equal "#.#", h.cells
      assert_equal 5, g.size
    end
  end

  # ASCII fast paths of #length, #[](i), #[](start, count) and String? == String (decision 399)
  class StringAsciiIndexTest < Minitest::Test
    def test_length
      assert_equal 0, "".length
      assert_equal 17, "abcdefghijklmnopq".length
      assert_equal 17, "abcdefghijklmnopé".length + 0
      assert_equal 3, "aéb".length
      assert_equal 12, "日本語abcdefghi".length
    end

    def test_index_ascii_prefix
      s = "abcdefghijklmnopé日本"
      assert_equal "a", s[0]
      assert_equal "p", s[15]
      assert_equal "é", s[16]
      assert_equal "日", s[17]
      assert_equal "本", s[18]
      assert_nil s[19]
      assert_equal "本", s[-1]
      t = "é" + "abcdefghij"
      assert_equal "a", t[1]
      assert_equal "j", t[10]
      assert_nil t[11]
    end

    def test_index_invalid_utf8
      b = "abcdefghij\xff"
      assert_equal "j", b[9]
      assert_equal 11, b.length
      assert_equal "c", b[2]
    end

    def test_slice_ascii_prefix
      s = "abcdefghijklmnopé日本"
      assert_equal "cde", s[2, 3]
      assert_equal "nopé", s[13, 4]
      assert_equal "p", s[15, 1]
      assert_equal "", s[19, 2]
      assert_nil s[20, 1]
      assert_equal "abcdefghij", "abcdefghij"[0, 100]
      assert_equal "", "abc"[3, 5]
      w = "abcdefghijé"
      assert_equal 11, w.length
      assert_equal "é", w[10]
      assert_nil w[11]
      assert_equal "jé", w[9, 2]
      assert_equal "ij日", "abcdefghij日"[8, 5]
      assert_nil "abc"[4, 1]
      assert_nil "abc"[1, -1]
      assert_equal "bc", "abc"[-2, 5]
    end

    def string_ascii_at(s, i) #: String?
      s[i]
    end

    def test_opt_eq
      s = "{{x}}"
      assert string_ascii_at(s, 0) == "{"
      refute string_ascii_at(s, 2) == "{"
      refute string_ascii_at(s, 9) == "{"
      assert string_ascii_at(s, 9) != "}"
      assert string_ascii_at("é", 0) == "é"
    end
  end

  # a loop whose condition reads a String local's length, and cannot change it, scans it once before the loop (decision 399)
  class StringLoopHoistTest < Minitest::Test
    #: (String) -> Array[String]
    def hoist_pairs(s)
      out = [] #: Array[String]
      i = 0
      while i < s.length
        c = s[i]
        two = s[i, 2]
        out << "#{c}#{two}" if c && two
        i += 1
      end
      out
    end

    def test_ascii_and_non_ascii
      assert_equal ["aab", "bbc", "cc"], hoist_pairs("abc")
      assert_equal ["hhé", "éél", "lll", "llo", "oo"], hoist_pairs("héllo")
      assert_equal ["xx"], hoist_pairs("x")
      assert_equal [], hoist_pairs("")
      tail = "abcdefgh" * 3 + "ü"
      assert_equal "üü", hoist_pairs(tail).last
      assert_equal "hhh", hoist_pairs("abcdefgh" * 2)[-1] + "h"
    end

    def test_negative_index_and_slices_past_the_end
      s = "abcd"
      got = [] #: Array[String?]
      i = 0
      until i >= s.length
        got << s[-1 - i] << s[i, 10] << s[s.length, 1] << s[s.length + 1, 1]
        i += 1
      end
      assert_equal ["d", "abcd", "", nil, "c", "bcd", "", nil, "b", "cd", "", nil, "a", "d", "", nil], got
    end

    def test_one_byte_string_index_is_a_new_string
      s = "a"
      c = nil #: String?
      i = 0
      while i < s.length
        c = s[i]
        i += 1
      end
      assert_equal "a", c
      refute s.equal?(c)
    end

    def test_reassigned_in_loop
      s = "abcdef"
      seen = [] #: Array[Integer]
      while s.length > 1
        seen << s.length
        s = s[2..] || ""
      end
      assert_equal [6, 4, 2], seen
    end

    def test_appended_in_loop
      s = +"ab"
      i = 0
      while i < s.length && i < 6
        s << "x" if i.even?
        i += 1
      end
      assert_equal "abxx", s
    end

    #: (String) -> void
    def self.hoist_bang(buf)
      buf << "!"
      nil
    end

    def test_passed_to_an_appending_method_in_loop
      s = +"ab"
      n = 0
      while n < s.length && n < 5
        StringLoopHoistTest.hoist_bang(s)
        n += 1
      end
      assert_equal "ab!!!!!", s
    end

    #: (String) -> Integer
    def self.hoist_count_then_append(buf)
      i = 0
      i += 1 while i < buf.length
      buf << "?"
      i
    end

    def test_out_parameter
      s = +"xyz"
      assert_equal 3, StringLoopHoistTest.hoist_count_then_append(s)
      assert_equal "xyz?", s
    end

    def test_lambda_assigns_before_loop
      s = "abc"
      shrink = -> { s = s[1..] || "" }
      count = 0
      while s.length > 0
        shrink.call
        count += 1
      end
      assert_equal 3, count
    end

    def test_block_in_loop_runs_after_it
      s = "ab"
      readers = [] #: Array[^() -> String?]
      i = 0
      while i < s.length
        readers << -> { s[0] }
        i += 1
      end
      s = "éz"
      assert_equal ["é", "é"], readers.map(&:call)
    end

    def test_nested_loops_share_the_scan
      s = "a{b}c{d}"
      keys = [] #: Array[String]
      i = 0
      while i < s.length
        w = [s]
        keys << "!" unless w.first.start_with?(s) && s.include?("}") && s.index("{") == 1
        if s[i] == "{"
          j = i + 1
          j += 1 while j < s.length && s[j] != "}"
          keys << (s[i + 1, j - i - 1] || "")
          i = j
        end
        i += 1
      end
      assert_equal ["b", "d"], keys
    end
  end

  ESCAPES = { "&" => "&amp;", "<" => "&lt;" }.freeze

  # A view in roundhouse's shape: partials append to the caller's String (decision 405).
  module Page
    #: (String, String) -> nil
    def self.row_into(io, name)
      io << "<li>"
      io << name
      io << "</li>"
      nil
    end

    #: (String, Array[String]) -> nil
    def self.list_into(io, names)
      io << "<ul>"
      names.each { |n| Page.row_into(io, n) }
      io << "</ul>"
      nil
    end

    #: (Array[String]) -> String
    def self.list(names)
      io = String.new
      Page.list_into(io, names)
      io
    end

    #: (String) -> nil
    def self.fail_into(io)
      io << "partial"
      raise ArgumentError, "stop"
    end

    # Returns its out parameter: the caller's use of the value is a use of its local (#128).
    #: (String) -> String
    def self.grow(io) = io << "+"

    #: (String, String, bool) -> String
    def self.field_into(line, value, first)
      line << "," unless first
      return line if value.empty?

      line << value
    end

    # Only passes io on: an out parameter too (#128).
    #: (String, Array[String]) -> nil
    def self.rows_into(io, names)
      names.each { |n| Page.row_into(io, n) }
      nil
    end

    #: (String, Hash[Symbol, String | Integer]) -> nil
    def self.cell_into(io, h)
      io << h[:a].to_s << "|"
      nil
    end

    #: (String, Array[Hash[Symbol, String | Integer]]) -> nil
    def self.cells_into(io, rows)
      rows.each { |h| Page.cell_into(io, h) }
      nil
    end
  end

  class OutParamTest < Minitest::Test
    def test_partials_append_to_the_callers_string
      assert_equal "<ul><li>a</li><li>b</li></ul>", Page.list(%w[a b])
      out = +"x"
      Page.row_into(out, "y")
      assert_equal "x<li>y</li>", out
    end

    def test_a_raise_keeps_the_appends
      out = +""
      begin
        Page.fail_into(out)
      rescue ArgumentError
        nil
      end
      assert_equal "partial", out
    end

    def test_a_returned_out_parameter
      s = +"a"
      Page.grow(s)
      assert_equal "a+", s.dup
      assert Page.grow(s) == "a++"
      t = Page.grow(s)
      assert_equal "a+++", t
      assert_equal "a+++", s
    end

    def test_a_field_builder_returning_its_line
      line = +""
      %w[x y z].each_with_index { |v, i| Page.field_into(line, v, i.zero?) }
      Page.field_into(line, "", false)
      assert_equal "x,y,z,", line
    end

    def test_a_pass_through_out_parameter
      out = +"<"
      Page.rows_into(out, %w[a b])
      assert_equal "<<li>a</li><li>b</li>", out.dup
      string_out_outer(out, [1, 2])
      assert_equal "<<li>a</li><li>b</li>12", out
    end

    def test_mixed_value_hash_elements
      out = +""
      Page.cells_into(out, [{ a: 1, b: "x" }, { a: "two" }])
      assert_equal "1|two|", out
    end
  end

  class HashReplacementTest < Minitest::Test
    def test_gsub_and_sub_with_a_hash
      assert_equal "a&lt;b&amp;c&lt;", "a<b&c<".gsub(/[&<]/, ESCAPES)
      assert_equal "a&lt;b<", "a<b<".sub(/</, ESCAPES)
      assert_equal "ab", "a>b".gsub(/>/, ESCAPES)
    end
  end
end

# slice's forms, typed and untyped, as []'s (decision 416).
module StringTests
  class SliceFormsTest < Minitest::Test
    def test_slice_forms
      s = "220-hello"
      assert_equal(["220", "2", "hel", "20", "20"], [s.slice(/\A([0-9]{3})-/, 1), s.slice(0), s.slice("hel"), s.slice(1..2), s.slice(1, 2)])
      u = s #: untyped
      assert_equal(["220", "220", "2", "hel", "20", "20"], [u.slice(/\A([0-9]{3})-/, 1), u.slice(/\d+/), u.slice(0), u.slice("hel"), u.slice(1..2), u.slice(1, 2)])
    end
  end
  # Ruby 3.4's String#append_as_bytes: a String's bytes or an Integer's low byte, appended with no encoding check.
  class StringAppendAsBytesTest < Minitest::Test
    def test_append_as_bytes
      s = "".b
      s.append_as_bytes("a", 0x62)
      s.append_as_bytes("\xC3\xA9".b, 0x100 + 0x21)
      assert_equal [0x61, 0x62, 0xC3, 0xA9, 0x21], s.bytes
      assert_equal 5, s.bytesize
      t = String.new
      assert_raises(TypeError) do
        t.append_as_bytes(1.5)
        nil
      end
    end

    # Found by TestFuzzDiff: MRI reads a pack format as it runs it, so an earlier directive's TypeError comes before a later bad directive.
    def test_pack_error_order
      assert_equal TypeError, begin; [593, 516].pack("aE>*"); rescue TypeError, ArgumentError => e; e.class; end
      assert_equal RangeError, begin; [-277, 27].pack("UE7"); rescue RangeError, TypeError, ArgumentError => e; e.class; end
      assert_equal ArgumentError, begin; [1].pack("C!"); rescue ArgumentError, TypeError => e; e.class; end
    end

    # Found by TestFuzzDiff: flags, signs and big arguments through the runtime format parser.
    def test_format_runtime_flags
      assert_equal " 0X000000000001CC", string_fmt_dyn("% 0#17X", 460)
      assert_equal "+0x000000000001cc", string_fmt_dyn("%+0#17x", 460)
      assert_equal "-0x00000000000000000000ff", string_fmt_dyn("%+0#25x", -255)
      assert_equal "-0B1000000000000000000000000000000000000000000000000000000000000000", string_fmt_dyn("% 0#25B", -9_223_372_036_854_775_808)
      assert_equal "+", string_fmt_dyn("%+.0d", 0)
      assert_equal "+    |", string_fmt_dyn("%-+5.0d|", 0)
      assert_equal "4611686018427387905.000000", string_fmt_dyn("%f", 4_611_686_018_427_387_905)
      assert_equal "+976", string_fmt_dyn("%+#.0f", 976)
      assert_equal "0x1.ecf2f60175038p+65", string_fmt_dyn("%.13a", 7.104144739428618e+19)
      assert_equal "-484.000000                 ", string_fmt_dyn("%-0#28f", -484)
      assert_equal "0000", string_fmt_dyn("%#.4o", 0)
      assert_equal "         00000000000000000000", string_fmt_dyn("%#29.20o", 0)
      assert_raises(RangeError) { string_fmt_dyn("%c", 2**31) }
      assert_raises(RangeError) { string_fmt_dyn("%c", -2**31 - 1) }
      assert_raises(ArgumentError) { string_fmt_dyn("%c", -1) }
    end
  end


  class StringOutMixedHashTest < Minitest::Test
    def test_out_param_through_mixed_hash
      s = +""
      string_mixed_outer(s, [{ a: 1, b: "x" }])
      assert_equal "[1", s
    end
  end

  # An indexed String ivar caches its length scan per value it holds (decision 454)
  class StrIvarScanner
    attr_reader :pos

    #: (String) -> void
    def initialize(input)
      @input = input
      @pos = 0
    end

    #: (String) -> void
    def reset(s)
      @input = s
      @pos = 0
    end

    def peek = @pos < @input.length ? @input[@pos] : nil

    def advance
      c = @input[@pos]
      @pos += 1
      c
    end

    def rest = @input[@pos, @input.size - @pos]

    def size = @input.size
  end

  class StrIvarCacheTest < Minitest::Test
    def test_cached_length_and_index
      sc = StrIvarScanner.new("abcdefghijklmnopqrstuvwxyz0123456789-ascii")
      assert_equal 42, sc.size
      assert_equal "a", sc.advance
      assert_equal "b", sc.peek
      assert_equal "bcdefghijklmnopqrstuvwxyz0123456789-ascii", sc.rest
      sc.reset("héllo wörld, ünïcode string past thirty-two bytes")
      assert_equal 49, sc.size
      assert_equal "h", sc.advance
      assert_equal "é", sc.advance
      assert_equal "llo", sc.rest[0, 3]
      sc.reset("short")
      assert_equal 5, sc.size
      assert_equal "s", sc.peek
      copy = sc.dup
      copy.reset("x" * 40)
      assert_equal 40, copy.size
      assert_equal 5, sc.size
    end

    def test_threads_read_one_object
      sc = StrIvarScanner.new("0123456789" * 10)
      sizes = Array.new(4) { Thread.new { (1..50).sum { sc.size } } }.map(&:value)
      assert_equal [5000, 5000, 5000, 5000], sizes
    end
  end

  # Long Strings (256 bytes and up) keep their ASCII flag and character count between calls (decision 464).
  class StrFactTest < Minitest::Test
    def test_ascii_long
      s = "line of text\n" * 40
      assert_equal 520, s.length
      assert_equal 12, s.index("\n")
      assert_equal 25, s.index("\n", 13)
      assert_equal 519, s.index("\n", -1)
      assert_nil s.index("\n", 520)
      assert_nil s.index("\n", 521)
      assert_equal 520, s.index("", 520)
      assert_equal 506, s.rindex("\n", 518)
      assert_equal 519, s.rindex("\n", -1)
      assert_nil s.rindex("z", 400)
      assert_equal "of text", s[5, 7]
      assert_equal "t", s[515]
      assert_nil s[520]
      assert_equal "", s[520, 3]
      m = /t(e)xt/.match(s, 300)
      assert_equal 307, m.begin(0)
      assert_equal 308, m.begin(1)
      assert_nil(/text/.match(s, 517))
      assert_equal 40, s.scan(/line/).size
    end

    def test_non_ascii_long
      s = "héllo wörld\n" * 40
      assert_equal 480, s.length
      assert_equal 560, s.bytesize
      assert_equal 11, s.index("\n")
      assert_equal 23, s.index("\n", 12)
      assert_equal 479, s.index("\n", -1)
      assert_nil s.index("\n", 481)
      assert_equal 467, s.rindex("\n", 478)
      assert_equal 475, s.rindex("ö", -1)
      assert_equal "wörld", s[18, 5]
      assert_equal "é", s[469]
      m = /w(ö)rld/.match(s, 300)
      assert_equal 306, m.begin(0)
      assert_equal 307, m.begin(1)
    end

    def test_same_length_strings_do_not_share
      a = "a" * 300
      b = ("é" * 150).b
      c = "é" * 150
      3.times do
        assert_equal 300, a.length
        assert_equal 300, b.length
        assert_equal 150, c.length
        assert_equal "a", a[299]
        assert_equal "é", c[149]
        assert_nil c[150]
      end
    end

    #: (String) -> [Integer, Integer, String]
    def refact(base)
      s = base.dup
      before = s.length
      s.setbyte(0, 0xC3)
      s.setbyte(1, 0xA9)
      [before, s.length, s]
    end

    def test_setbyte_drops_the_cached_fact
      base = "a" * 300
      before, after, s = refact(base)
      assert_equal 300, before
      assert_equal 299, after
      assert_equal "é", s[0]
      refute_predicate s, :ascii_only?
      assert_equal 0, s.index("é")
      assert_equal 1, s.index("a")
      assert_equal 300, base.length
    end

    # an index inside a long String's ASCII prefix is a byte index; past its first multibyte character it is not (decision 520)
    def test_ascii_prefix_then_non_ascii
      [255, 256, 257, 1000].each do |n|
        s = ("a" * n) + "é" + ("b" * 300) + "ü" + "c"
        chars = s.chars
        [0, 255, 256, n - 1, n, n + 1, n + 2, n + 300, n + 301, n + 302, n + 303].each do |k|
          assert_equal [n, k, chars[k]], [n, k, s[k]]
          assert_equal [n, k, chars[k, 3]&.join], [n, k, s[k, 3]]
        end
        assert_equal chars[n - 2..n + 2].join, s[n - 2..n + 2]
        b = s.b
        assert_equal [n, "\xC3".b, "\xA9".b], [n, b[n], b[n + 1]]
        assert_equal "b" * 3, b[n + 2, 3]
      end
    end

    #: (String) -> String
    def str_fact_early_high(s)
      t = s.dup
      t.setbyte(10, 0xC3)
      t.setbyte(11, 0xA9)
      t
    end

    def test_ascii_prefix_after_mutation
      s = "x" * 600
      assert_equal "x", s[500]
      s << "é"
      s << ("y" * 300)
      assert_equal ["x", "é", "y", "y"], [s[599], s[600], s[601], s[900]]
      assert_equal "xéy", s[599, 3]
      t = str_fact_early_high(s)
      assert_equal ["é", "x", "x", "é", "y"], [t[10], t[11], t[598], t[599], t[600]]
      assert_equal "xxé", t[597, 3]
      u = "z" * 400
      assert_equal "z", u[399]
      u = u[0, 100].to_s + "ö" + u[101..].to_s
      assert_equal ["ö", "z", "zzz"], [u[100], u[399], u[397, 3]]
      v = "w" * 400
      v = v.sub("wwwww", "wwwwwñ")
      assert_equal ["ñ", "w", "w"], [v[5], v[400], v[6]]
      assert_nil v[401]
    end

    # pieces read from one buffer and frozen, as prism's loader does: each frozen, its neighbours and copies not (decision 522)
    def test_frozen_slices_of_one_buffer
      io = StringIO.new("abcdefghij" * 3_000)
      frozen = Array.new(2_000) { io.read(7).to_s.freeze }
      loose = Array.new(500) { io.read(5).to_s }
      GC.start
      assert(frozen.all?(&:frozen?))
      refute(loose.any?(&:frozen?))
      refute frozen[1_000].dup.frozen?
      refute (+frozen[3]).frozen?
      assert_equal "abcdefg", frozen[0]
      assert_equal %w[abcde fghij], loose.last(2)
    end

    def test_threads
      s = "0123456789" * 30
      t = "é123456789" * 30
      got = Array.new(4) { |i| Thread.new { (1..50).sum { (i.even? ? s : t).length + (s.index("9", 285) || 0) } } }.map(&:value)
      assert_equal [29_450, 29_450, 29_450, 29_450], got
    end
  end

  # unpack of a literal format of starred integer directives is an Array[Integer] (decision 465).
  class StringUnpackIntsTest < Minitest::Test
    # H, h, B and b give a String of digits, "" past the end, never nil: its methods are direct calls
    def test_unpack1_digits
      assert_equal ["6162", "1626", "0110000101100010", "10000110"], ["ab".unpack1("H*").upcase, "ab".unpack1("h*").upcase, "ab".unpack1("B*").strip, "ab".unpack1("b8").strip]
      assert_equal [0, 0, "62", "61"], ["".unpack1("H*").size, "".unpack1("B4").size, "ab".unpack1("H*", offset: 1).downcase, "ab".unpack1("H2 a").downcase]
      assert_raises(ArgumentError) { "ab".unpack1("H*", offset: 3) }
    end

    def test_code_points
      pts = "h\u00e9llo \u65e5\u672c".unpack("U*")
      assert_equal [104, 233, 108, 108, 111, 32, 26_085, 26_412], pts
      assert_equal 53_193, pts.sum
      assert_equal 26_412, pts.max
      assert_equal [], "".unpack("U*")
    end

    def test_bytes_and_words
      assert_equal [104, 195, 169], "h\u00e9".unpack("C*")
      assert_equal [-61, -87], "\u00e9".unpack("c*")
      assert_equal [0x6162, 0x6364], "abcd".unpack("n*")
      assert_equal [0x6261, 0x6463], "abcde".unpack("v*")
      assert_equal [0x61626364], "abcdef".unpack("N*")
      assert_equal [97, 98, 0x6364], "abcd".unpack("C2n*")
      assert_equal [98, 99], "abc".unpack("C*", offset: 1)
    end

    def test_malformed_utf8
      assert_raises(ArgumentError) { "a\xFFb".b.unpack("U*") }
    end
  end

  class StringRebindTest < Minitest::Test
    def test_replace_and_clear_on_a_local
      s = +"k"
      s << "a"
      s.replace("m")
      s << "n"
      assert_equal "mn", s
      c = +"k"
      c << "b"
      c.clear
      c << "c"
      assert_equal "c", c
      other = "keep"
      t = +""
      t.replace(other)
      t << "!"
      assert_equal ["keep", "keep!"], [other, t]
    end

    def test_replace_through_an_out_parameter
      x = +"w"
      string_refill(x)
      assert_equal "zq", x
    end
  end
end

module StringTests
  class Money
    #: (Integer) -> void
    def initialize(cents) = @cents = cents

    #: () -> String
    def to_s = "$#{@cents / 100}.#{format("%02d", @cents % 100)}"
  end

  # Interpolated Integers are written into one buffer; presized lines/split/codepoints (decision 488).
  class StringInterpIntTest < Minitest::Test
    def test_integers
      i = -42
      z = 0
      max = 9_223_372_036_854_775_807
      min = -max - 1
      assert_equal "item--42--84", "item-#{i}-#{i * 2}"
      assert_equal "0", "#{z}"
      assert_equal "-42", "#{i}"
      assert_equal "9223372036854775807|-9223372036854775808", "#{max}|#{min}"
      assert_equal "#{max}#{min}#{max}#{min}#{max}#{min}", [max, min, max, min, max, min].join
      s = "mid"
      assert_equal "a-42mid0b", "a#{i}#{s}#{z}b"
      assert_equal "mid-42", "#{s}#{i}"
      assert_equal "-42mid", "#{i}#{s}"
      assert_equal "n[in-42ner]-42", "n[#{"in#{i}ner"}]#{i}"
      assert_equal "$12.05 x3", "#{Money.new(1205)} x#{3}"
      assert_equal "3 $0.07", "#{1 + 2} #{Money.new(7)}"
      out = ""
      300.times { |k| out = "#{out}#{k}" }
      assert_equal (0...300).to_a.join, out
      t = "x#{i}"
      t << "y"
      assert_equal ["x-42y", false], [t, t.frozen?]
      assert_equal "x-42", "x#{i}"
    end

    def test_binary_interp
      b = "\xff".b
      r = "x#{b}#{1}"
      assert_equal [Encoding::ASCII_8BIT, 3, [120, 255, 49]], [r.encoding, r.bytesize, r.bytes]
    end

    def test_presized_splits
      assert_equal [], "".lines
      assert_equal ["a"], "a".lines
      assert_equal ["a\n", "b\n", "c"], "a\nb\nc".lines
      big = (1..2000).map(&:to_s).join("\n")
      assert_equal 2000, big.lines.size
      assert_equal 2000, big.split.size
      assert_equal 2000, big.split("\n").size
      assert_equal [], "".split
      assert_equal ["a"], " a ".split
      assert_equal ["a", "b", "c"], "abc".split("")
      assert_equal ["a", "b,c"], "a,b,c".split(",", 2)
      assert_equal [], "".codepoints
      assert_equal [233, 97], "éa".codepoints
    end
  end

  # Each interpolated part is evaluated, and its value taken, at its turn (decision 489).
  class InterpOrderTest < Minitest::Test
    def setup
      @n = 1
      @s = "p"
    end

    #: () -> Integer
    def bump
      @n += 1
    end

    #: () -> String
    def swap
      @s = "q"
    end

    def test_assignments
      j = 0
      assert_equal "a1b2c2", "a#{j += 1}b#{j += 1}c#{j}"
      t = "q"
      assert_equal "qzz", "#{t}#{t = "z"}#{t}"
      k = 1
      assert_equal "12z", "#{k}#{k += 1}#{"#{t}"}"
      m = 5
      assert_equal "5-6-x6", "#{m}-#{m += 1}-#{"x#{m}"}"
      n = 7
      assert_equal "7-8", "#{n}-#{n += 1}"
    end

    def test_calls
      x = [1, 2, 3]
      assert_equal "1-2", "#{x.shift}-#{x.shift}"
      assert_equal "1-2|2", "#{@n}-#{bump}|#{@n}"
      assert_equal "p-q", "#{@s}-#{swap}"
      w = "a"
      g = -> { w = "b" }
      assert_equal "ab", "#{w}#{g.call}"
      [1].each { |q| assert_equal "bb#{q}", "#{w}#{g.call}#{q}" }
    end

    def test_mutated_string
      s = +"a"
      assert_equal "axax", "#{s}#{s << "x"}"
      s = +"a"
      assert_equal "axax", "#{s << "x"}#{s}"
      s = +"a"
      assert_equal "aax", "#{s}#{s += "x"}"
    end

    def test_mixed_and_build
      i = 0
      out = ""
      3.times { out = "#{out}#{i += 1}#{i}" }
      assert_equal "112233", out
      lead = "s"
      assert_equal "s1s2", "#{lead}#{i -= 2}#{lead}#{i += 1}"
    end
  end
end

module StringTests
  class FourPrefixTest < Minitest::Test
    def test_start_and_end_with_four
      assert "%i[a]".start_with?("%w", "%W", "%i", "%I")
      refute "[a]".start_with?("%w", "%W", "%i", "%I")
      assert "a.rb".end_with?(".py", ".js", ".go", ".rb")
      refute "a.c".end_with?(".py", ".js", ".go", ".rb")
    end
  end

  # index/rindex/byteindex/byterindex with a Regexp and a start; Symbol#[] with a Regexp or String
  class StringRegexpIndexTest < Minitest::Test
    def test_regexp_index_from
      assert_equal [3, 5, nil, 2, nil, 2, nil], ["blablabla".index(/.l./, 1), "helloYOU.".index(/\GYOU/, 5), "helloYOU.".index(/\GYOU/), "われわれ".index(/わ/, 1), "ruby".index(//, 12), "abc".index(/c/, -1), "abc".index(/a/, -4)]
      assert_equal [5, 2, 1, 2, nil, 3], ["blablabla".rindex(/.{1}/, 5), "ありがりがとう".rindex(/が/, 3), "abcabc".rindex(/(?<=a)b/, 3), "abc".rindex(/c/, -1), "abc".rindex(/x/, 10), "hello".rindex(/l+/, 9)]
      assert_equal [3, 3, 3, 3, 3], ["blablabla".byteindex(/.l./, 1), "わab".byteindex(/a/, 3), "blablabla".byterindex(/.{5}/, 3), "わab".byterindex(/a/, 4), "わab".byterindex(/a/, -1)]
      assert_raises(IndexError) { "わab".byteindex(/a/, 1) }
    end

    def test_symbol_index_regexp_and_string
      assert_equal ["ll", "e", "ell", nil, nil], [:hello[/l+/], :hello[/(h)(e)/, 2], :hello["ell"], :hello["z"], :hello[/z/]]
    end
  end

  # decision 581: several sets are their intersection (the bang forms are in strbuf_test.rb)
  class StringCharSetsTest < Minitest::Test
    def test_count_delete_squeeze_with_several_sets
      assert_equal [2, 1, 7, 6], ["hello world".count("lo", "o"), "hello".count("lo", "o"), "hello world".count("a-z", "^l"), "hello world".count("a-z", "^l", "^h")]
      assert_equal ["heo", "ab", "he "], ["hello".delete("l", "lo"), "a-b".delete("a-", "-"), "hello world".delete("a-z", "^h", "^e")]
      assert_equal ["aaabccc", "aaabbbccc", "abbbc"], ["aaabbbccc".squeeze("a-z", "b"), "aaabbbccc".squeeze("x", "a-z"), "aaabbbccc".squeeze("a-z", "^b", "^d")]
      assert_equal 1, "a^b".count("^", "^")
    end
  end

  # decision 598: a method that only answers nil, interpolated
  class NilCall
    attr_reader :log

    def initialize = @log = []

    def path
      nil
    end

    def noisy
      @log << "noisy"
      nil
    end

    def say(x)
      @log << x
      x
    end

    def url = "unix://#{path}"
  end

  class StringNilInterpolationTest < Minitest::Test
    def test_nil_answers
      c = NilCall.new
      assert_equal ["unix://", "[]", "", :s, true], [c.url, "[#{c.path}]", "#{c.path}", :"s#{c.path}", /x#{c.path}y/.match?("xy")]
    end

    def test_order
      c = NilCall.new
      assert_equal "ab", "#{c.say("a")}#{c.noisy}#{c.say("b")}"
      assert_equal %w[a noisy b], c.log
      d = NilCall.new
      assert(/\A#{d.say("a")}#{d.noisy}#{d.say("b")}\z/.match?("ab"))
      assert_equal %w[a noisy b], d.log
    end
  end

  class ShorthandInterpolationTest < Minitest::Test
    def setup = @name = "ada"

    def test_shorthand
      assert_equal "hi ada!", "hi #@name!"
      assert "x-y" =~ /(\w)-(\w)/
      assert_equal "y/x", "#$2/#$1"
      assert_match(/\A#@name\z/, "ada")
    end
  end

  class ManyAffixesTest < Minitest::Test
    #: (untyped) -> untyped
    def string_affixes(u) = [u.start_with?("a", "b", "c", "d", "h"), u.end_with?("a", "b", "c", "d", "z"), u.end_with?("a", "b", "p")]

    def test_more_than_the_overloads_take
      pre = %w[a h]
      s = "http"
      assert_equal [true, true, true], [s.start_with?(*pre), s.start_with?("x", *pre), s.start_with?("a", "b", "c", "d", "h")]
      assert_equal [true, true, false], [s.end_with?("a", "b", "c", "d", "p"), :http.start_with?(*pre), :http.end_with?("a", "b", "c", "d", "e")]
      assert_equal [[true, false, true]] * 2, [string_affixes("http"), string_affixes(:http)]
    end

    def test_regexp_match_block
      assert_equal ["c", nil, "a"], [/b(.)/.match("abc") { |m| m[1].to_s }, /q/.match("abc") { |m| m[0].to_s }, :abc.match(/b/) { |m| m.pre_match }]
    end
  end
end

def string_raised
  yield
  "nothing raised"
rescue StandardError => e
  "#{e.class}: #{e.message}"
end

module StringTests
  class CloneFreezeTest < Minitest::Test
    def test_clone_keeps_drops_or_adds_the_flag
      s = "ab".dup.freeze
      t = "ab".dup
      assert_equal [true, false, true, false], [s.clone.frozen?, s.clone(freeze: false).frozen?, t.clone(freeze: true).frozen?, t.clone.frozen?]
      refute t.frozen?
    end

    def test_values_that_are_always_frozen
      assert_equal "ArgumentError: can't unfreeze Integer", string_raised { 1.clone(freeze: false) }
      assert_equal "ArgumentError: can't unfreeze Symbol", string_raised { :a.clone(freeze: false) }
      assert_equal "ArgumentError: can't unfreeze Float", string_raised { 1.5.clone(freeze: false) }
      assert_equal [1, :a], [1.clone(freeze: true), :a.clone]
    end
  end
end

module StringTests
  class EachLineEnumTest < Minitest::Test
    def test_arguments
      assert_equal %w[a b], "a\nb\n".each_line(chomp: true).to_a
      assert_equal [["a,", "b"], %w[a b]], ["a,b".each_line(",").to_a, "a,b".each_line(",", chomp: true).to_a]
      assert_equal %w[A B], "a\nb".each_line(chomp: true).map(&:upcase)
      e = "a\nb".each_line(chomp: true)
      assert_nil e.size
      assert_equal %w[a b], [e.next, e.next]
    end
  end

  # sub and gsub whose replacement is a Hash only at run time (decision 646).
  class StringUntypedHashTest < Minitest::Test
    #: (untyped) -> untyped
    def u(x) = x

    def test_replacement
      s = "hello"
      by = u({ "l" => "L" })
      assert_equal %w[heLLo heLlo heLLo heLLo], [s.gsub(/l/, by), s.sub(/l/, by), s.gsub("l", by), s.gsub(u(/l/), by)]
      assert_equal %w[heLLo ho], [s.gsub(/l/, u("L")), s.gsub(/[el]/, u({}))]
      assert_raises(TypeError) { s.gsub(/l/, u(1)) }
      x = +"hello"
      x.gsub!(/l/, by)
      assert_equal "heLLo", x
    end
  end

  class UptoExclusiveTest < Minitest::Test
    #: (untyped) -> untyped
    def u(v) = v

    def test_enumerator
      assert_equal %w[a b c d], "a".upto("e", true).to_a
      assert_equal %w[a b c d e], "a".upto("e", false).to_a
      assert_equal [], "a".upto("a", true).to_a
      assert_equal ["a"], "a".upto("a").to_a
      assert_equal %w[9 10], "9".upto("11", true).to_a
      assert_equal [], "b".upto("a", true).to_a
      assert_equal %w[a b], u("a").upto("c", true).to_a
      assert_equal %w[a b c], u("a").upto("c").to_a
      assert_equal ['#<Enumerator: "a":upto("c", true)>', '#<Enumerator: "a":upto("c")>'], ["a".upto("c", true).inspect, "a".upto("c").inspect]
    end

    def test_block
      seen = [] #: Array[String]
      "a".upto("d", true) { |s| seen << s }
      "x".upto("z", false) { |s| seen << s }
      "a".upto("e", true) do |s|
        next if s == "b"
        break if s == "d"

        seen << s
      end
      assert_equal %w[a b c x y z a c], seen
    end
  end
end
