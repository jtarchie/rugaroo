# rbs_inline: enabled

require "minitest/autorun"
require "erb"

# ERB (decision 111): each trim mode's output, comments, literal tags,
# percent lines and result_with_hash, as MRI renders them.
module ErbTests
  class ErbTest < Minitest::Test
    #: () -> Array[Integer]
    def pair = [1, 2]

    def test_trim_modes
      list = pair
      plain = ERB.new("<% list.each do |i| %>\n  item <%= i %>\n<% end %>\ndone\n")
      assert_equal "\n  item 1\n\n  item 2\n\ndone\n", plain.result(binding)
      angle = ERB.new("<% list.each do |i| %>\n  item <%= i %>\n<% end %>\ndone\n", trim_mode: "<>")
      assert_equal "  item 1\n  item 2\ndone\n", angle.result(binding)
      gt = ERB.new("<% list.each do |i| %>\n  item <%= i %>\n<% end %>\ndone\n", trim_mode: ">")
      assert_equal "  item 1  item 2done\n", gt.result(binding)
      dash = ERB.new("<%- list.each do |i| -%>\n  item <%= i -%>\n<%- end -%>\ndone\n", trim_mode: "-")
      assert_equal "  item 1  item 2done\n", dash.result(binding)
      percent = ERB.new("% list.each do |i|\n  item <%= i %>\n% end\n%% literal\ndone\n", trim_mode: "%")
      assert_equal "  item 1\n  item 2\n% literal\ndone\n", percent.result(binding)
      both = ERB.new("% list.each do |i|\n  <%= i -%>\n% end\nend\n", trim_mode: "%-")
      assert_equal "  1  2end\n", both.result(binding)
    end

    def test_comments_literals_and_hash
      assert_equal "a b <% c %%> d 2\n", ERB.new("a <%# note %>b <%% c %%> d <%= 1 + 1 %>\n").result
      assert_equal "Hi Ada, 42", ERB.new("Hi <%= name %>, <%= n * 2 %>").result_with_hash(name: "Ada", n: 21)
      total = 0
      ERB.new("<% pair.each { |i| total += i } %>").result(binding)
      assert_equal 3, total
      assert_equal "&lt;b&gt; &amp; &quot;q&quot;", ERB::Util.html_escape("<b> & \"q\"")
      assert_equal "x&#39;y", ERB::Util.h("x'y")
      assert_equal ["a%20b%2Fc%3Fd%3D%C3%A9%26~x_y-z.1", "12"], [ERB::Util.url_encode("a b/c?d=é&~x_y-z.1"), ERB::Util.u(12)]
    end

    def test_multiline_and_nested
      tpl = ERB.new(<<~T, trim_mode: "-")
        <%- pair.each do |i| -%>
        <%- [i, i * 10].each do |j| -%>
        <%= i %>:<%= j %>
        <%- end -%>
        <%- end -%>
      T
      assert_equal "1:1\n1:10\n2:2\n2:20\n", tpl.result(binding)
    end

    # A template's code is the method's own, for decision 543's question of who holds a String.
    def test_append_to_a_shared_string
      a = +"a"
      b = a
      ERB.new("<% a << 'b' %>").result(binding)
      assert_equal %w[ab ab], [a, b]
      assert_equal "ab|abc|abc", ERB.new("<%= b %>|<% a << 'c' %><%= b %>|<%= a %><% b << 'd' %>").result(binding)
      assert_equal %w[abcd abcd], [a, b]
      seen = [] #: Array[String]
      %w[q r].each do |w|
        x = +"-"
        y = x
        seen << ERB.new("<% 2.times { x << w } %><%= y %>").result(binding) << y
      end
      assert_equal %w[-qq -qq -rr -rr], seen
    end

    def test_store_then_append
      held = [] #: Array[String]
      c = +"c"
      ERB.new("<% held << c %>").result(binding)
      c << "1"
      assert_equal [["c1"], "c1"], [held, c]
      d = +"d"
      assert_equal "d", ERB.new("<%= d %><% d << '!' << '?' %>").result(binding)
      assert_equal "d!?", d
      e = +"e" # nothing else holds it: a plain buffer
      assert_equal "e ef 2", ERB.new("<%= e %> <% e << 'f' %><%= e %> <%= e.size %>").result(binding)
    end
  end

  class Page
    attr_reader :log, :same

    #: (Array[String]) -> void
    def initialize(items)
      @items = items
      @made = 0
      @log = +""
      @same = @log
    end

    #: (String) -> String
    def item(text) = "[#{text}]"

    #: () -> String
    def render
      ERB.new("<% @items.each do |i| @made += 1; @log << i %><%= item(i) %><% end %> <%= @made %><% @late = 5 %>").result(binding) + @late.to_s
    end
  end

  module Shout
    TEMPLATE = ERB.new("<%= @word %>!")

    #: () -> String
    def shout
      @word = "hey"
      TEMPLATE.result(binding)
    end
  end

  class Shouter
    include Shout
  end

  class ErbIvarTest < Minitest::Test
    def test_reads_and_writes_the_objects_ivars
      page = Page.new(%w[a b])
      assert_equal "[a][b] 25", page.render
      assert_equal %w[ab ab], [page.log, page.same]
      assert_equal "hey!", Shouter.new.shout
    end
  end
end
