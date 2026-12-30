# frozen_string_literal: true

# Every way a gem reads a String it built.
module Reading
  def self.make(t)
    s = String.new
    s << t
    s
  end

  def self.kind(x)
    case x
    when Integer then :int
    when String then :str
    else :other
    end
  end

  def self.word(x)
    case x
    when "ab" then :ab
    when /^z/ then :z
    else :no
    end
  end

  def self.key
    k = make("ab")
    h = { k => 1, "z" => 2 }
    k << "c"
    [h["ab"], h[make("ab")], h[make("z")], h.key?(make("z")), h.keys]
  end

  def self.eq
    a = make("ab")
    [a == "ab", "ab" == a, a == make("ab"), a.eql?("ab"), a.equal?(a), a.equal?(make("ab")), a != "x", a.hash == "ab".hash]
  end

  def self.classes
    a = make("ab")
    [a.class, a.is_a?(String), a.is_a?(Comparable), String === a, a.respond_to?(:upcase), kind(a), word(a), word(make("zz")), a.nil?, a.instance_of?(String)]
  end

  def self.text
    a = make("ab")
    ["#{a}!", a + "c", "c" + a, a * 2, [a, "x"].join("-"), format("%s|%5s", a, a), a.to_sym, a =~ /b/, a[0], a[0, 2], a.length, a.upcase, a.start_with?("a"), a.sub("a", "z")]
  end

  def self.lists
    a = make("b")
    l = [a, "a", make("b")]
    [l.sort, l.uniq, l.include?("b"), l.index("b"), l.max, l == ["b", "a", "b"], l.map(&:upcase), l.group_by { |x| x }, l.tally, l - ["b"], l.count(a)]
  end

  def self.numbers = [Integer(make("42")), make("7").to_i, Float(make("1.5"))]

  def self.freezing
    a = make("ab")
    b = a.freeze
    [a.frozen?, b.equal?(a), a.dup.frozen?, a.clone.frozen?, begin; a << "x"; rescue FrozenError => e; e.message; end]
  end

  def self.each_way
    out = []
    make("ab\ncd").each_line { |l| out << l.chomp }
    make("xy").each_char { |c| out << c }
    out << (make("").empty? ? "empty" : "full")
    out
  end
end
