# rbs_inline: enabled

require "minitest/autorun"
require "strscan"

module RegexpTests
  # /x is stripped before the groups are counted and translated, wherever a pattern is built (decision 24).
  class RegexpExtendedTest < Minitest::Test
    def test_scan_groups_ignore_x_comments
      assert_equal [["a"], ["a"]], "a b a".scan(/(a) # (note)/x)
      assert_equal [["a", "b"]], "ab".scan(/(a) # (note)
                                           (b)/x)
      assert_equal [], "a b a".scan(/(a) b # (note)/x)
      assert_equal ["a", "a"], "a b a".scan(/a # (note)/x) # no groups: strings, not rows
    end

    def test_rooted_regexp_new_lookbehind
      assert ::Regexp.new("(?<=a)b").match?("ab")
      refute ::Regexp.new("(?<=a)b").match?("cb")
    end

    def test_interpolated_x_scan
      note = "(a) # (note)"
      assert_equal ["a"], "a a".match(/#{note}/x).captures
      assert_equal "a", "a".match(/#{note}/x)[1]
    end

    def test_regexp_new_extended_option
      re = Regexp.new("(a) # (note)\n b", Regexp::EXTENDED)
      assert_equal 2, re.options
      assert_equal "(a) # (note)\n b", re.source
      assert_equal ["a"], "ab".match(re).captures
      assert_nil "a b a".match(re)
      assert_equal "a-", "ab".sub(re, "\\1-")
      assert Regexp.new("a b", "x").match?("ab")
      assert_equal "/a b/mx", Regexp.new("a b", "mx").inspect
      assert_equal "/a b/ix", Regexp.new("a b", Regexp::EXTENDED | Regexp::IGNORECASE).inspect
      assert Regexp.new("a b", Regexp::EXTENDED | Regexp::IGNORECASE).match?("AB")
    end

    def test_timeout_error_class
      assert_equal RegexpError, Regexp::TimeoutError.superclass
    end

    # regexp2 patterns (lookaround) take Ruby's empty-match rule too
    def test_alt_find_all
      assert_equal "a-c", "abc".gsub(/(?<=a)b*/, "-")
      assert_equal "é |a\n|b é\n", "é a\nb é\n".gsub(/\b(?=\w)/, "|")
      # Onigmo's ^ does not match after a final newline (regexp2's would)
      assert_equal "> a\n", "a\n".gsub(/^(?=)/, "> ")
      assert_equal [""], "a\n".scan(/^(?!x)/)
      assert_equal "> a\n> b\n", "a\nb\n".gsub(/^(?=.)/, "> ")
      assert_equal false, "a\n".match?(/\n^(?!x)/)
      assert_equal true, "a\n^".match?(/a\n\^(?!x)/)
      assert_equal true, "ab".match?(/[^c]^?(?!x)b/)
    end
  end

  # #102: grep/grep_v with a block set $~ for each test, as MRI's
  class RegexpGrepLastMatchTest < Minitest::Test
    def test_grep_block_last_match
      assert_equal ["b", "b"], ["aba", "aba"].grep(/a(b)a/) { $1 }
      "z" =~ /z/
      got = ["abc", "def"].grep(/b/) { |e| [e, $&] }
      assert_equal [[["abc", "b"]], nil], [got, $~]
      "z" =~ /z/
      assert_equal [["abc"], "z"], [["abc", "def"].grep(/b/), $&]
      inv = ["abc", "def"].grep_v(/e/) { |e| [e, $~.nil?] }
      assert_equal [[["abc", true]], "e"], [inv, $&]
    end

    # `::Regexp.last_match(n)` reads the frame's $~ as `Regexp.last_match(n)` does (Homebrew's expand_elf_dst).
    def test_rooted_last_match
      out = "$ORIGIN/lib:${LIB}".gsub(/\$({?)([A-Z]+)(}?)/) { "<#{::Regexp.last_match(2)}#{::Regexp.last_match(1).empty?}>" }
      assert_equal "<ORIGINtrue>/lib:<LIBfalse>", out
    end

    def test_escape_symbol
      assert_equal ["a\\.b", "x\\+"], [Regexp.escape(:"a.b"), Regexp.quote("x+")]
    end

    # A binary String (not valid UTF-8) matches byte by byte (decision 324): Homebrew's magic-number checks.
    def test_binary_subject
      data = "\xFD7zXZ\x00\x01\x02".b
      assert_equal [true, 2, "z", true, false], [data.match?(/\A\xFD7zXZ\x00/n), data =~ /zX/n, data.match(/7(z)X/n)&.[](1),
                                                 /\A\xFD/n === data, "\x1f\x8b\xff".b.match?(/\A\xFD/n)]
    end
  end
end

module RegexpTests
  class RegexpPosixPropertyTest < Minitest::Test
    def test_posix_named_properties
      assert_equal "ab_1", "ab_1 é"[/\p{Word}+/]
      assert_equal "é", "ab_1 é"[/\p{Word}\z/]
      assert_equal 2, "ab!" =~ /\P{Word}/
      assert_equal 0, "x y" =~ /[\p{Word}]\s[\p{^Word}y]/
      assert_equal 0, "Ab" =~ /\p{Upper}\p{lower}/
      assert_equal %w[a b], "a b".scan(/\p{Alpha}/)
    end

    def test_nil_not_match
      s = ["ab", nil][1]
      assert_equal true, s !~ /b/
      t = ["ab", nil][0]
      assert_equal false, t !~ /b/
    end
  end
end

module RegexpTests
  # A pattern that is one lookahead runs its first match on RE2, its other uses on regexp2 (decision 332).
  class RegexpWholeLookaheadTest < Minitest::Test
    AHEAD = /(?=\*|_|(  |\\)(?=\n)|`)/

    def test_first_match_is_empty_with_groups
      s = "abc def  \nghi *x* `y`"
      assert_equal 7, s =~ AHEAD
      m = AHEAD.match(s)
      assert_equal [7, 7, "  "], [m&.begin(0), m&.end(0), m&.[](1)]
      assert_nil "plain" =~ AHEAD
      assert_equal 0, "aaab".index(/(?=a+(?=b))|(?=b)/)
    end

    def test_every_match_and_scanner
      assert_equal "ab|  \nc|*d|`", "ab  \nc*d`".gsub(AHEAD, "|")
      ss = StringScanner.new("ab*cd`e")
      assert_equal "ab", ss.scan_until(AHEAD)
      ss.getch
      assert_equal "cd", ss.scan_until(AHEAD)
    end
  end
end

module RegexpTests
  # The UTF-8 validity of a large subject is remembered across matches; a broken String of the same length must not inherit it.
  class RegexpLargeSubjectTest < Minitest::Test
    def test_large_subject_validity_is_not_stale
      big = "abc def " * 100
      bad = big[0, big.size - 1] + "\xFF"
      raised = [] #: Array[bool]
      [big, bad, big, bad].each do |s|
        begin
          s.match?(/\Aabc/)
          raised << false
        rescue ArgumentError
          raised << true
        end
      end
      assert_equal [false, true, false, true], raised
      assert_equal [true, 0, "abc"], [bad.b.match?(/\Aabc/n), big =~ /abc/, big.match(/\Aabc/)&.[](0)]
    end
  end
end

module RegexpTests
  # A pattern that is one ASCII class, a class with +, or an ASCII literal matches without RE2's machinery (decision 347):
  # every String and StringScanner entry point answers as MRI does, on ASCII, multibyte and empty subjects.
  class RegexpFastPathTest < Minitest::Test
    def test_simple_patterns_everywhere
      s = "ab12 é日9 x=1/y?z"
      assert_equal "ab23 é日0 x=2/y?z", s.gsub(/\d/) { |d| ((d.to_i + 1) % 10).to_s }
      assert_equal ["12", "9", "1"], s.scan(/\d+/)
      assert_equal ["ab12", "é日9", "x", "1", "y", "z"], s.split(/[\s\/?=]+/)
      assert_equal 2, s =~ /\d/
      assert_equal 10, s =~ /=1/ # a character index, not a byte offset
      assert s.match?(/日9/)
      refute "".match?(/\d/)
      assert_nil "abc" =~ /\d+?x/
      assert_equal "a-b-c", "a b c".gsub(/ /, "-")
      assert_equal ["1", "2"], "1a2".scan(/\d/)
      assert_equal 1, "aab".index(/ab/)
      assert_equal ["ab", "12"], "ab12".match(/\A[a-z]+/).to_a + [$~.post_match]
      assert_equal "X日X", "a日b".gsub(/[ab]/, "X")
    end

    def test_scanner_with_simple_patterns
      ss = StringScanner.new("let x = 10 + foo;")
      toks = [] #: Array[String]
      until ss.eos?
        next if ss.skip(/\s+/)

        t = ss.scan(/\d+/) || ss.scan(/[a-z_]+/) || ss.scan(/[=+;]/) || ss.getch
        toks << t if t
      end
      assert_equal ["let", "x", "=", "10", "+", "foo", ";"], toks
    end
  end
end

module RegexpTests
  class RegexpCoreGapsTest < Minitest::Test
    def test_linear_time
      assert_equal [true, false, true, true, false], [Regexp.linear_time?(/.(?<=(a))/), Regexp.linear_time?(/(a)\1/), Regexp.linear_time?(/[\x80-\xff]/n), Regexp.linear_time?(/(?=a)b/), Regexp.linear_time?(/(?<n>a)\k<n>/)]
      assert_equal [true, false], [Regexp.linear_time?("a+"), Regexp.linear_time?("(a)\\1")]
    end

    def test_fixed_encoding
      # /u is left out: rugaroo's literals drop the u/e/s flags (rubyRegexFlags), so it answers false.
      assert_equal [false, true, false], [/needle/.fixed_encoding?, /文字化け/.fixed_encoding?, /needle/n.fixed_encoding?]
    end

    def test_match_with_pos
      re = /(.).(.)/
      assert_equal [["1", "3"], ["1", "3"], ["が", "う"]], [re.match("01234", 1)&.captures, re.match("01234", -4)&.captures, re.match("ありがとう", 2)&.captures]
      assert_equal [nil, nil, nil], [re.match("01234", 4), re.match("01234", 10), re.match("01234", -10)]
      assert_equal [nil, nil, 1], [/\Ab/.match("ab", 1), /^b/.match("ab", 1), /(?<=a)b/.match("ab", 1)&.begin(0)]
    end

    def test_match_data_deconstruct_keys
      m = /(?<f>foo)(?<b>bar)?/.match("foobar")
      assert m
      if m
        assert_equal({ f: "foo", b: "bar" }, m.deconstruct_keys(nil))
        assert_equal({ f: "foo", b: "bar" }, m.deconstruct_keys([:f, :b]))
        assert_equal [{}, {}, { f: "foo" }, { b: "bar" }], [m.deconstruct_keys([:f, :b, :c]), m.deconstruct_keys([:c, :f]), m.deconstruct_keys([:f, :c]), m.deconstruct_keys([:b])]
      end
      m2 = /(?<f>foo)(?<b>bar)?/.match("foo")
      assert_equal({ f: "foo", b: nil }, m2&.deconstruct_keys(nil))
    end
  end
end

module RegexpExtendedTests
  # decision 364: `$~ = m` sets the frame's last match
  class LastMatchAssignTest < Minitest::Test
    def test_assign_last_match
      "cd" =~ /(c)/
      m = $~
      "x" =~ /y/
      assert_nil $~
      $~ = m
      assert_equal "c", $1
      $~ = nil
      assert_nil $1
    end
  end
end

module RegexpExtendedTests
  # decision 368: re.match(str, pos) sets $~ as the one-argument form does
  class MatchPosLastMatchTest < Minitest::Test
    def test_match_pos_sets_last_match
      m = /(.).(.)/.match("01234", 1)
      assert_equal ["1", "3"], m&.captures
      assert_equal "1", $1
      assert_equal "123", $~&.[](0)
    end

    def test_fixed_encoding_flag
      assert_equal [true, false, 16, "/a/"], [/needle/u.fixed_encoding?, /needle/.fixed_encoding?, /a/u.options, /a/u.inspect]
      assert_equal false, /a/u == /a/
    end

    def test_g_holds_each_match_to_the_last
      assert_equal "__a b", "  a b".gsub(/\G /, "_")
      assert_equal %w[1 1 2], "112a3".scan(/\G\d/)
      assert_equal [%w[1 1], ["2", nil]], "112a3".scan(/\G(\d)(\d)?/)
      assert_equal ["", "", "b"], "aab".split(/\Ga/)
      assert_equal "<a><a><>b<a><>", "aaba".gsub(/\Ga?/) { |m| "<#{m}>" }
      assert_equal "ee b", "éé b".gsub(/\Gé/, "e")
      assert_equal ["ab ", "ab"], "ab ab".scan(/\G\b\w+ ?/)
      assert_equal "-\nb", "a\nb".gsub(/\G^./, "-")
      part = "a"
      assert_equal %w[a a], "aaba".scan(/\G#{part}/)
      assert_equal %w[a a], "aaba".scan(Regexp.new("\\Ga"))
      s = +"aaba"
      s.gsub!(/\Ga/, "c")
      assert_equal "ccba", s
    end

    def test_linebreak_and_match_position
      assert_equal(["x", "y", "z"], "x\r\ny\nz".split(/\R/))
      m = "ab cd".match(/\G\s/, 2)
      assert_equal([" ", 2], [m.to_s, m.begin(0)])
      assert_nil("ab cd".match(/\G\s/, 1))
      assert_equal(" ", /\G\s/.match("ab cd", 2).to_s)
      assert_equal("b", "abc".match(/b/, 1).to_s)
    end
  end
  # A literal compiles its pattern at its first use or when the program starts (--regexp-compile, decision 471): the
  # same answers either way, and nothing that only reads the source needs the compile.
  class RegexpCompileTimeTest < Minitest::Test
    UNUSED = /(?<year>\d{4})-(?<mon>\d\d)/i
    LOOKBEHIND = /(?<=a)b+/
    SHARED = /\A(\w+)@(\w+)\z/
    SCANNED = /[a-z]+/

    def test_source_and_identity_without_a_match
      assert_equal "(?<year>\\d{4})-(?<mon>\\d\\d)", UNUSED.source
      assert_equal "/(?<year>\\d{4})-(?<mon>\\d\\d)/i", UNUSED.inspect
      assert_equal "(?i-mx:(?<year>\\d{4})-(?<mon>\\d\\d))", UNUSED.to_s
      assert_equal Regexp::IGNORECASE, UNUSED.options
      assert UNUSED.casefold?
      assert UNUSED.frozen?
      assert_equal UNUSED, /(?<year>\d{4})-(?<mon>\d\d)/i
      assert UNUSED.hash == /(?<year>\d{4})-(?<mon>\d\d)/i.hash # the trace logs operands, and the two hashes differ from MRI's
      refute_equal UNUSED, /(?<year>\d{4})-(?<mon>\d\d)/
      assert_equal 1, { UNUSED => 1 }[/(?<year>\d{4})-(?<mon>\d\d)/i]
    end

    def test_names_then_match
      re = /(?<a>x)(?<b>y)?/
      assert_equal ["a", "b"], re.names
      assert_equal({ "a" => [1], "b" => [2] }, re.named_captures)
      assert_equal "x", re.match("zx")[:a]
    end

    def test_first_use_from_several_threads
      results = Array.new(8) do |i|
        Thread.new { SHARED.match("user#{i}@host#{i}")&.captures }
      end.map(&:value)
      assert_equal (0...8).map { |i| ["user#{i}", "host#{i}"] }, results
    end

    def test_first_use_of_a_lookbehind_from_several_threads
      results = Array.new(4) { |i| Thread.new { ("a" + "b" * (i + 1))[LOOKBEHIND] } }.map(&:value)
      assert_equal ["b", "bb", "bbb", "bbbb"], results
    end

    def test_first_use_by_a_scanner
      s = StringScanner.new("abc def")
      assert_equal "abc", s.scan(SCANNED)
      assert_nil s.scan(SCANNED)
      assert_equal " def", s.scan(/ [a-z]+/)
      assert_equal ["abc", "def"], "abc def".scan(SCANNED)
    end

    # /i also matches Unicode's multi-character case folds; the compiler expands the literal (rxFold).
    def test_case_folds_of_a_literal
      assert "straße".match?(/STRASSE/i)
      assert "SS".match?(/ß/i)
      assert "ﬀ".match?(/FF/i)
      refute "strase".match?(/STRASSE/i)
      refute "straße".match?(/STRASSE/)
    end

    def test_literal_in_a_branch_never_taken
      taken = [1].empty? ? "x".match?(/(?<never>y)/) : "x".match?(/x/)
      assert taken
    end

    def test_marshal_of_an_unused_literal
      copy = Marshal.load(Marshal.dump(/a(?<n>b)+c/m))
      assert_equal "a(?<n>b)+c", copy.source
      assert_equal Regexp::MULTILINE, copy.options
      assert copy.match?("abbc")
      refute copy.match?("ac")
    end

    def test_interpolated_pattern_still_raises_where_it_is_built
      bad = "("
      raised = begin
        /a#{bad}/
        false
      rescue RegexpError
        true
      end
      assert raised
    end
  end

  # A gsub/sub block's value replaces each match through its to_s; a String block needs none (decision 489).
  class GsubBlockTest < Minitest::Test
    class Tag
      #: (String) -> void
      def initialize(s)
        @s = s
      end

      #: () -> String
      def to_s = "<#{@s}>"
    end

    def test_string_block
      assert_equal "A-B-c", "a-b-c".gsub(/[ab]/) { |m| m.upcase }
      assert_equal "A-b-c", "a-b-c".sub(/[ab]/) { |m| m.upcase }
      assert_equal "xx-xx", "ab-cd".gsub(/\w+/) { "xx" }
      assert_equal "", "".gsub(/a/) { |m| m * 2 }
      assert_equal "nothing", "nothing".gsub(/z/) { |m| m + m }
      assert_equal "ëë-é", "ë-é".sub("ë") { |m| m * 2 }
      words = %w[one two]
      assert_equal "one two !", "a b !".gsub(/\w/) { words.shift || "" }
    end

    def test_other_blocks
      assert_equal "3-3-c", "aaa-bbb-c".gsub(/[ab]+/) { |m| m.size }
      assert_equal "--c", "a-b-c".gsub(/[ab]/) { nil }
      assert_equal "<a>-<b>-c", "a-b-c".gsub(/[ab]/) { |m| Tag.new(m) }
      assert_equal "1-b", "a-b".sub(/\w/) { |m| m == "a" ? 1 : m }
      assert_equal "1.5x", "ax".sub("a") { 1.5 }
    end

    def test_last_match
      assert_equal "[b]-[d]", "ab-cd".gsub(/\w(\w)/) { "[#{$1}]" }
      assert_equal "2-cd", "ab-cd".sub(/(\w)(\w)/) { $~.size - 1 }
    end
  end
end

module RegexpExtendedTests
  class RegexpOnigmoWordsTest < Minitest::Test
    def test_bad_escape_messages
      {
        '\xn' => 'invalid hex escape: /\xn/',
        '\u{0ffffff}' => 'invalid Unicode range: /\u{0ffffff}/',
        '\u{abcX}' => 'invalid Unicode list: /\u{abcX}/',
        '\u{}' => 'invalid Unicode list: /\u{}/',
        '\u304' => 'invalid Unicode escape: /\u304/'
      }.each do |src, msg|
        e = assert_raises(RegexpError) { Regexp.new(src) }
        assert_equal msg, e.message
      end
    end

    def test_empty_union
      assert_equal "(?!)", Regexp.union.source
      assert_nil Regexp.union =~ "x"
    end

    def test_last_match_by_name
      /(?<test>[A-Z]+.*)/ =~ "TEST123"
      assert_equal "TEST123", Regexp.last_match(:test)
      assert_equal "TEST123", Regexp.last_match("test")
      assert_raises(IndexError) { Regexp.last_match(:missing) }
      assert_raises(TypeError) { Regexp.last_match(Object.new) }
    end
  end

  # fixed_anchor: true matches against the whole string, so \A, ^ and lookbehind see the text before the pointer.
  class RegexpFixedAnchorTest < Minitest::Test
    def test_fixed_anchor
      s = StringScanner.new("xxab", fixed_anchor: true)
      s.pos = 2
      got = [s.fixed_anchor?, s.scan(/\Aab/), s.scan(/^ab/), s.check(/(?<=x)ab/), s.match?(/ab/), s.scan(/(?<=x)(a)b/),
             s[1], s.pos, s.pre_match]
      s.pos = 0
      got += [s.scan_until(/(?<=x)a/), s.exist?(/b/)]
      assert_equal [true, nil, nil, "ab", 2, "ab", "a", 4, "xx", "xxa", 1], got
    end

    def test_fixed_anchor_lines
      u = StringScanner.new("ab\ncd", fixed_anchor: true)
      u.pos = 3
      got = [u.scan(/^cd/)]
      u.pos = 4
      assert_equal ["cd", nil], got << u.scan(/^d/)
    end

    def test_default_anchor
      t = StringScanner.new("xxab")
      t.pos = 2
      assert_equal [false, false, "ab"], [StringScanner.new("a", fixed_anchor: false).fixed_anchor?, t.fixed_anchor?, t.scan(/\Aab/)]
    end
  end

  class SharedGroupNameTest < Minitest::Test
    def test_groups_of_one_name_stay_apart
      re = /\A(?:\/f\/(?<splat>.*?)\.(?<splat>.*))\Z/
      assert_equal({ "splat" => [1, 2] }, re.named_captures)
      m = re.match("/f/a/b.txt")
      raise "no match" unless m

      assert_equal ["a/b", "txt"], m.captures
      assert_equal "txt", m["splat"]
      ahead = /(?<a>x)(?!q)(?<b>y)(?<a>z)?/
      assert_equal({ "a" => [1, 3], "b" => [2] }, ahead.named_captures)
      assert_equal "[y]", "xyz".sub(ahead, '[\k<b>]')
    end

    def test_backreference
      m = /(?<q>['"])(?!z).*?\k<q>/.match(%q(a "b" 'c'))
      assert_equal '"b"', m && m[0]
    end
  end
end
