# frozen_string_literal: true

require "minitest/autorun"

# $~ after every core method that takes a pattern (decision 171). Each test sets it with a match of its own first ("z" at
# 0), so a method that forgets to set it answers a stale one.
module LastMatchTests
  #: (MatchData?) -> String
  def self.at(m) = m ? "#{m[0]}@#{m.begin(0)}" : "nil"

  #: (untyped, untyped) -> Array[String]
  def self.untyped_calls(s, re)
    out = []
    "z" =~ /z/
    s.sub(re, "")
    out << at($~)
    s.gsub(re, "")
    out << at($~)
    s[re]
    out << at($~)
    s.index(re)
    out << at($~)
    s.rindex(re)
    out << at($~)
    s.partition(re)
    out << at($~)
    s.rpartition(re)
    out << at($~)
    "z" =~ /z/
    s.start_with?(re)
    out << at($~)
    s.scan(re)
    out << at($~)
    "z" =~ /z/
    s.match?(re)
    out << at($~)
    re.match(s, 2)
    out << at($~)
    s.split(re)
    out << at($~)
    out
  end

  class LastMatchTest < Minitest::Test
    def lm(m) = LastMatchTests.at(m)

    def test_sub_and_gsub
      "z" =~ /z/
      assert_equal "a-cab", "abcab".sub(/b/, "-")
      assert_equal "b@1", lm($~)
      assert_equal "a-ca-", "abcab".gsub(/(b)/, "-")
      assert_equal "b@4", lm($~)
      assert_equal "b", $1
      assert_equal "abca", $`
      assert_equal "", $'
      "abc".sub(/q/, "-")
      assert_nil $~
      "z" =~ /z/
      "abc".gsub(/q/, "-")
      assert_nil $~
      "abcb".sub("b", "-")
      assert_equal "b@1", lm($~)
      "abcb".gsub("b", "-")
      assert_equal "b@3", lm($~)
      "abcb".gsub("q", "-")
      assert_nil $~
      "abcb".gsub(/[bc]/, "b" => "1", "c" => "2")
      assert_equal "b@3", lm($~)
      :abc.to_s.sub(/c/, "")
      assert_equal "c@2", lm(Regexp.last_match)
    end

    def test_bang_methods
      s = +"abcab"
      "z" =~ /z/
      s.sub!(/b/, "-")
      assert_equal "b@1", lm($~)
      s.sub!(/q/, "-")
      assert_nil $~
      s.gsub!(/a/, "-")
      assert_equal "a@3", lm($~)
      s.gsub!(/q/, "-")
      assert_nil $~
      s.slice!(/b/)
      assert_equal "b@4", lm($~)
      s.slice!(/b/)
      assert_nil $~
      s[/c/] = "bb"
      assert_equal "c@2", lm($~)
    end

    def test_block_forms
      "z" =~ /z/
      seen = []
      "abab".gsub(/b/) do
        seen << lm($~)
        "x" =~ /x/
        "-"
      end
      assert_equal %w[b@1 b@3], seen
      assert_equal "b@3", lm($~)
      "abab".sub(/b/) do
        "xy" =~ /y/
        "-"
      end
      assert_equal "y@1", lm($~)
      "a1b2".scan(/([a-z])(\d)/) { |_l, _d| "y" =~ /y/ }
      assert_equal "b2@2", lm($~)
      "abab".gsub(/q/) { "-" }
      assert_nil $~
    end

    def test_index_family
      "z" =~ /z/
      assert_equal "bc", "abcbc"[/bc/]
      assert_equal "bc@1", lm($~)
      assert_nil "abc"[/q/]
      assert_nil $~
      assert_equal "c", "abcbc"[/b(c)/, 1]
      assert_equal "c", $1
      "abc".slice(/c/)
      assert_equal "c@2", lm($~)
      "abcb".rindex(/b/)
      assert_equal "b@3", lm($~)
      "abcb".rindex(/b/, 2)
      assert_equal "b@1", lm($~)
      "abc".rindex(/q/)
      assert_nil $~
      "abcb".byteindex(/b/, 2)
      assert_equal "b@3", lm($~)
      "abc".index(/a/, 9)
      assert_nil $~
      "z" =~ /z/
      "abc".index("b")
      "abc".rindex("b")
      "abc"["b"]
      "abc".partition("b")
      "abc".rpartition("b")
      "abc".start_with?("a")
      "abc".match?(/b/)
      "abc".end_with?("c")
      "abc".split("b")
      assert_equal "z@0", lm($~)
    end

    def test_partition_start_with_split
      "abcb".partition(/b/)
      assert_equal "b@1", lm($~)
      "abcb".rpartition(/b/)
      assert_equal "b@3", lm($~)
      "abcb".partition(/q/)
      assert_nil $~
      "abcb".start_with?(/ab/)
      assert_equal "ab@0", lm($~)
      "abcb".start_with?(/b/)
      assert_nil $~
      "z" =~ /z/
      "a,b".split(/,/)
      assert_nil $~
      "a,b,c".split(/,/, 2)
      assert_equal ",@1", lm($~)
    end

    def test_scan
      "z" =~ /z/
      "a1b2".scan(/[a-z]/)
      assert_equal "b@2", lm($~)
      "ab".scan(/\d/)
      assert_nil $~
      "a1b2".scan(/([a-z])(\d)/)
      assert_equal "b", $1
    end

    def test_eqq_and_enumerables
      "z" =~ /z/
      assert(/b/ === "abc") # rubocop:disable Style/CaseEquality
      assert_equal "b@1", lm($~)
      refute(/q/ === "abc") # rubocop:disable Style/CaseEquality
      assert_nil $~
      assert(%w[a xb cb].any?(/b/))
      assert_equal "b@1", lm($~)
      refute(%w[ab b c].all?(/b/))
      assert_nil $~
      assert(%w[a c].none?(/b/))
      assert_nil $~
      "z" =~ /z/
      %w[a b].grep(/b/)
      %w[a b].grep_v(/b/)
      assert_equal "z@0", lm($~)
      assert_equal %w[1 2], %w[a1 b b2].grep(/[ab](\d)/) { $1 }
      assert_equal "b2@0", lm($~)
      %w[b a].grep(/b/) { |x| x }
      assert_nil $~
    end

    #: (untyped) -> untyped
    def classify(v)
      "z" =~ /z/
      case v
      when /q(.)/, /a(.)/ then $1
      when Symbol then $~
      else [lm($~)]
      end
    end

    def test_case
      assert_equal "b", classify("ab")
      assert_equal "b", classify(:ab)
      assert_nil classify(:zz)
      assert_equal ["nil"], classify(3)
      assert_equal ["nil"], classify("zz")
      list = [/a(.)/, /b(.)/]
      got = %w[ab bc zz].map do |v|
        case v
        when /x/ then "x"
        when *list then $1
        else lm($~)
        end
      end
      assert_equal %w[b c nil], got
    end

    def test_untyped_receiver
      assert_equal %w[b@1 b@3 b@1 b@1 b@3 b@1 b@3 nil b@3 z@0 b@3 nil], LastMatchTests.untyped_calls("abcb", /b/)
      assert_equal %w[nil nil nil nil nil nil nil nil nil z@0 nil nil], LastMatchTests.untyped_calls("abcb", /q/)
    end

    class Name < String; end

    def test_string_subclass
      "z" =~ /z/
      assert_equal "a-c", Name.new("abc").sub(/b/, "-")
      assert_equal "b@1", lm($~)
      Name.new("abcb")[/c/]
      assert_equal "c@2", lm($~)
    end

    def with_default(str = "abc"[/c/]) = [str, lm($~)]

    def test_default_value
      assert_equal ["c", "c@2"], with_default
      assert_equal %w[q nil], with_default("q")
    end

    def other_method = "y" =~ /y/

    def test_per_method_and_assignment
      "z" =~ /z/
      other_method
      assert_equal "z@0", lm($~)
      $~ = /b/.match("ab")
      assert_equal "b@1", lm($~)
      $~ = nil
      assert_nil Regexp.last_match
      s = "a,b,c"
      firsts = []
      while (m = s[/\A([a-z]),?/])
        firsts << $1
        s = s[m.size..].to_s
      end
      assert_equal %w[a b c], firsts
      assert_nil $~
    end
  end

  # gsub(pat) without a block: an Enumerator of the matches, each the frame's $~ while it is looked at.
  class GsubEnumeratorTest < Minitest::Test
    def texts(str) = str.gsub(/a(.)/).map { $1 }

    def indexed(str) = str.gsub(/[ac]/).with_index { |m, i| "#{m}#{i}" }

    def test_each_match_is_the_last
      "hello" =~ /l/
      e = "hello world".gsub(/o/)
      assert_equal "l", $~[0]
      assert_equal %w[o o], e.to_a
      assert_equal 7, $~.begin(0)
      assert_equal([4, 7], e.map { $~.begin(0) })
      assert_equal %w[b c], texts("abac")
      assert_equal [], "abc".gsub(/z/).to_a
      assert_nil $~
    end

    def test_value
      assert_equal "a0bc1", indexed("abc")
      assert_equal("aa0bcc1", "abc".gsub(/([ac])/).with_index { |m, i| "#{m}#{$1}#{i}" })
      assert_equal "c", $1
      assert_equal("a1c", "abc".gsub("b").with_index(1) { |_, i| i })
      assert_equal("a!bc!", "abc".gsub(/[ac]/).each { |m| "#{m}!" })
      assert_equal ["#<Enumerator: \"abc\":gsub(/b/)>", nil], ["abc".gsub(/b/).inspect, "abc".gsub(/b/).size]
    end
  end

  # defined? of a match's group is nil when the match has none, which only the run knows.
  class DefinedTest < Minitest::Test
    #: (String) -> Array[String?]
    def answers(s)
      s =~ /(b)|(c)/
      [defined?($1), defined?($2), defined?($3), defined?($&), defined?($+), defined?($~)]
    end

    def test_groups
      v = "global-variable"
      assert_equal [v, nil, nil, v, v, v], answers("ab")
      assert_equal [nil, v, nil, v, v, v], answers("c")
      assert_equal [nil, nil, nil, nil, nil, v], answers("z")
    end

    def test_conditions
      "ab" =~ /(b)|(c)/
      assert_equal "one", defined?($1) ? "one" : "none"
      assert_equal "none", defined?($2) ? "one" : "none"
      assert_equal "b", defined?($1) && $1
      refute defined?($2)
    end

    def test_inside_a_larger_operand
      "ab" =~ /(b)|(c)/
      assert_equal ["method", nil], [defined?($1.upcase), defined?($2.upcase)]
      assert_equal ["expression", nil], [defined?([$1]), defined?([1, $2])]
      assert_equal ["expression", "assignment"], [defined?($2 || 1), defined?(_x = $2)]
    end
  end

  class PastTheEndTest < Minitest::Test
    def test_match_past_the_end
      assert_equal ["", ""], ["".match(/\z/, 10).to_s, "ab".match(/\z/, 3).to_s]
      assert_nil "ab".match(/b/, 9)
      assert_equal [false, true, nil], ["ab".match?(/\z/, 3), "ab".match?(/\z/, 2), "ab".index(/\z/, 3)]
      assert_equal "", :ab.match(/\z/, 3).to_s
    end

    def test_scan_by_a_string
      assert_equal [["x", "x"], ["."], ["", ""]], ["axbx".scan("x"), "a.b".scan("."), "a".scan("")]
      seen = [] #: Array[untyped]
      assert_equal "axbx", "axbx".scan("x") { |m| seen << m }
      assert_equal ["x", "x"], seen
    end

    def test_a_slice_of_a_match
      m = "a.b.com".match(/^(.*)\.(com|org)$/)
      assert_equal ["a.b", "com"], m[1..2] if m
      assert_equal ["a.b", "com"], m[1, 2] if m
      assert_nil m[9..] if m
    end
  end
end
