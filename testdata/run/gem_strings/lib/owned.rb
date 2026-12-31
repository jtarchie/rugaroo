# A new String one local holds alone while it changes is typed; where it leaves the local it is shared again (decision 643).
module Owned
  Log = []

  def self.plain(words)
    out = +""
    words.each { |w| out << w << "," }
    out.chomp!(",")
    out
  end

  # The caller's appends reach every holder of what a method returned.
  def self.kept
    s = plain(%w[a b])
    Log << s
    s << "!"
    Log.last
  end

  def self.early(words)
    out = String.new
    words.each do |w|
      return out if w == "stop"

      out << w
    end
    out << "|end"
  end

  def self.last_use(h)
    s = +"x"
    s << "y"
    h[:a] = s
    h[:b] = h[:a]
    h[:a] << "z"
    h
  end

  # Held, then edited through the local: both see it.
  def self.held_then_edited
    s = +"x"
    list = [s]
    s << "y"
    list
  end

  def self.held_in_loop
    list = []
    s = +""
    3.times do |i|
      s << i.to_s
      list << s
    end
    list
  end

  def self.new_each_turn
    list = []
    i = 0
    while i < 3
      s = +"n"
      s << i.to_s
      list << s
      i += 1
    end
    list.each { |x| x << "!" }
    list
  end

  # The local keeps last turn's String when this turn does not set it.
  def self.set_some_turns
    list = []
    i = 0
    while i < 3
      if i != 1
        s = +"t"
      end
      s << i.to_s
      list << s
      i += 1
    end
    list
  end

  def self.two_holders
    s = +"q"
    a = b = s
    a << "1"
    [a, b, s]
  end

  def self.codepoint(c)
    s = +"a"
    s << c
    s << 66
    s.concat("c")
    s
  end

  def self.wrong(v)
    s = +"a"
    s << v
    s
  end

  def self.edits
    s = +"  hello world  "
    s.strip!
    s.sub!("hello") { |m| m.upcase }
    s[0, 1] = "J"
    s.gsub!(/o/, "0") if s.include?("w")
    cut = s.slice!(0, 2)
    changed = s.tr!("z", "y") ? "yes" : "no"
    s = s[0..-2]
    s += "#{cut}#{changed}"
    s.replace(s + s.size.to_s)
    s
  end

  def self.later
    s = +"l"
    add = lambda { |x| s << x }
    add.call("1")
    add.call("2")
    s
  end

  def self.ensured
    s = +"e"
    return s
  ensure
    s << "nsured"
  end

  def self.passed
    s = +"p"
    grow(s)
    s << "."
    s
  end

  def self.grow(x) = x << "assed"

  def self.look(x) = x.size

  def self.read_by_call
    s = +"four"
    s << look(s).to_s
    s << look(s).to_s
    s
  end

  def self.dupped
    s = +"d"
    t = s.dup
    keep = [t]
    t << "up"
    s << "0"
    [s, t, keep]
  end

  def self.maybe(yes)
    if yes
      s = +"m"
      s << "1"
    end
    s
  end

  def self.nil_first(yes)
    s = nil
    s = String.new if yes
    s << "x" if s
    s
  end

  def self.block_value = [1, 2].map { |i| s = +""; s << "v" << i.to_s }

  def self.or_value(x)
    s = +"o"
    s << "r"
    x || s
  end

  def self.unicode
    s = String.new
    s << "h\u00e9"
    s << "llo"
    [s.size, s[1], s.reverse, s]
  end
end
