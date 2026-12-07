# A computed send that forwards a block, in user code (decision NNN).
def go(o, m, &b) = o.__send__(m, &b)
def wrap(o, m) = go(o, m) { |x, y| yield x, y }
go([1, "a"], :first) if ARGV.size > 99
p wrap({ a: 1, b: 2 }, :select) { |k, v| v > 1 }
p go([1, "a"], :first) { nil }

# a yield in a block passed to a def that keeps its block as &b is a used value
def fwd(o, &b) = o.select(&b)
def fwd_wrap(o) = fwd(o) { |x, y| yield x, y }
p fwd_wrap({ a: 1, b: 2 }) { |k, v| v > 1 }
