# A gem for testdata/errors/strbuf.txtar's gem cases (decision NNN, §3.2): what it does with a String it is handed.
module Sbg
  def self.collect
    [yield]
  end

  def self.call_name(o)
    o.name.upcase
  end

  def self.feed(o)
    o.add("x")
  end
end
