# Mutable Strings shared by reference (decision 543): each case appends through an alias and prints what MRI prints.

# alias_assign
def sb0_case
  s = +"a"
  t = s
  s << "b"
  p t
  p s
end
sb0_case

# alias_assign_rev
def sb1_case
  s = +"a"
  t = s
  t << "b"
  p s, t
end
sb1_case

# alias_chain
def sb2_case
  a = +"1"
  b = a
  c = b
  d = c
  a << "x"
  d << "y"
  p a, b, c, d
end
sb2_case

# annotated_container_param
#: (Array[String]) -> void
def sb3_decorate(rows)
  rows.each { |r| r << ";" }
end

def sb3_case
  rows = [+"a", +"b"]
  sb3_decorate(rows)
  puts rows.join
end
sb3_case

# annotated_readonly
#: (String) -> Integer
def sb4_len(s) = s.size
#: (String) -> String
def sb4_shout(s) = s.upcase

def sb4_case
  a = +"a"
  b = a
  a << "b"
  p sb4_len(b), sb4_shout(b), sb4_len("lit"), sb4_shout("x")
end
sb4_case

# array_dup_shares
def sb5_case
  a = [+"a"]
  b = a.dup
  b[0] << "x"
  puts a[0]
end
sb5_case

# array_elem_alias
def sb6_case
  rows = [+"a", +"b"]
  x = rows[0]
  x << "1"
  puts rows[0]
  rows[0] << "2"
  puts x
end
sb6_case

# array_elem_append
def sb7_case
  rows = [+"a", +"b"]
  rows.each { |r| r << "\n" }
  print rows[0], rows[1]
  puts rows.join("|")
end
sb7_case

# array_elem_index
def sb8_case
  rows = [+"a", +"b"]
  rows[0] << "x"
  rows.last << "y"
  rows.first << "z"
  puts rows[0], rows[1]
end
sb8_case

# array_of_arrays_alias
def sb9_case
  row = [+"a"]
  grid = [row, row]
  grid[0][0] << "!"
  puts grid[1][0], row[0]
end
sb9_case

# array_plain_then_buf
def sb10_case
  s = +"s"
  a = ["lit"]
  a << s
  s << "!"
  puts a[0], a[1]
end
sb10_case

# array_store
def sb11_case
  s = +"a"
  arr = [s]
  s << "b"
  p arr
  p arr[0]
end
sb11_case

# array_store_push
def sb12_case
  s = +"a"
  arr = []
  arr << s
  arr.push(s)
  s << "b"
  puts arr[0], arr[1]
  puts arr.size
end
sb12_case

# array_two_arrays
def sb13_case
  s = +"s"
  a = [s]
  b = [s]
  a[0] << "1"
  puts b[0]
  c = a
  c[0] << "2"
  puts b[0], s
end
sb13_case

# block_local_shadow
def sb14_case
  s = +"outer"
  t = s
  [+"i1", +"i2"].each { |s| s << "!" }
  s << "?"
  p t
end
sb14_case

# block_pass_freeze
def sb15_case
  rows = [+"a", +"bb"]
  rows.each { |r| r << "!" }
  rows.each(&:freeze)
  begin
    rows[0] << "x"
  rescue FrozenError
    puts "frozen"
  end
  puts rows[0]
end
sb15_case

# block_pass_symbol
def sb16_case
  rows = [+"a", +"bb"]
  rows.each { |r| r << "!" }
  p rows.map(&:size), rows.map(&:upcase), rows.count(&:empty?), rows.sum(&:size)
  p rows.select(&:empty?).size
end
sb16_case

# case_when
def sb17_case
  s = +"a"
  t = s
  s << "b"
  case t
  when "ab" then puts "match"
  else puts "no"
  end
  case "ab"
  when t then puts "match2"
  end
  puts(t =~ /b/ ? "re" : "nore")
  p t.to_sym, t.to_i, t.length, t.upcase, t[0], t[-1], t * 2, t + "c", t % [], t.bytes
end
sb17_case

# chain_assign
def sb18_case
  a = b = +"z"
  a << "1"
  p a, b
end
sb18_case

# clone_new
def sb19_case
  s = +"a"
  t = s
  c = s.clone
  s << "b"
  p c, t, c.equal?(s)
end
sb19_case

# closure_lambda
def sb20_case
  s = +"a"
  add = -> { s << "b" }
  add.call
  add.()
  p s
end
sb20_case

# closure_proc
def sb21_case
  s = +"a"
  t = s
  pr = proc { |x| s << x }
  pr.call("1")
  pr.("2")
  p t
end
sb21_case

# closure_ret
def sb22_counter
  buf = +""
  [-> { buf << "x" }, -> { buf }]
end

def sb22_case
  inc, get = sb22_counter
  inc.call
  inc.call
  puts get.call
end
sb22_case

# cmp_methods
def sb23_case
  s = +"a"
  t = s
  s << "b"
  p t.between?("aa", "ac"), t.casecmp?("AB"), t.match?(/b/), t.end_with?("b"), "xaby".index(t), "ab".eql?(t), "ab".equal?(t), t.empty?, t.nil?, t.is_a?(String), t.class, t.respond_to?(:<<), t.frozen?, String === t, t.instance_of?(String), t.inspect, t.bytesize
end
sb23_case

# codepoint
def sb24_case
  s = +"a"
  t = s
  s << 66
  s << 0x3b1
  p t
end
sb24_case

# concat_self
def sb25_case
  s = +"ab"
  t = s
  s.concat(s, s)
  p t
  s << s
  p t
end
sb25_case

# cond_fresh_plain
def sb26_label(flag, buf)
  flag ? buf : "none"
end

def sb26_case
  s = +"a"
  t = s
  x = sb26_label(true, s)
  y = sb26_label(false, s)
  s << "b"
  p x, y, t
end
sb26_case

# dup_new
def sb27_case
  s = +"a"
  t = s
  d = s.dup
  s << "b"
  p d, t
  p d.equal?(s), t.equal?(s)
  d << "c"
  p d, s
end
sb27_case

# dup_then_alias
def sb28_case
  s = +"a"
  d = s.dup
  e = d
  d << "x"
  s << "y"
  p s, d, e
end
sb28_case

# each_char_snapshot
def sb29_case
  s = +"ab"
  t = s
  cs = t.chars
  bs = t.bytes
  ls = t.lines
  s << "c"
  p cs, bs, ls, t.split(""), t.scan(/./)
end
sb29_case

# each_dup
def sb30_case
  rows = [+"a", +"b"]
  copy = rows.map { |r| r.dup }
  copy.each { |r| r << "!" }
  puts rows.join, copy.join
  same = rows.dup
  same.each { |r| r << "?" }
  puts rows.join
end
sb30_case

# each_with_object
def sb31_case
  words = %w[a b c]
  out = words.each_with_object(+"") { |w, acc| acc << w }
  t = out
  out << "!"
  p t
end
sb31_case

# each_with_object_arr
def sb32_case
  rows = [+"a", +"b"]
  acc = rows.each_with_object([]) { |r, a| a << r }
  acc[0] << "!"
  puts rows[0]
end
sb32_case

# early_return
def sb33_build(flag)
  s = +"a"
  t = s
  s << "b"
  return t if flag

  s << "c"
  s
end

def sb33_case
  p sb33_build(true), sb33_build(false)
end
sb33_case

# elem_first_last
def sb34_case
  rows = [+"a", +"b"]
  rows.first << "1"
  rows.last << "2"
  rows[0] << "3"
  puts rows[0], rows[1]
end
sb34_case

# empty_identity
def sb35_case
  a = +""
  b = +""
  c = a
  p a.equal?(b), a.equal?(c)
  a << "x"
  p b, c
  p a.object_id == b.object_id
end
sb35_case

# ensure_path
def sb36_build
  s = +"a"
  t = s
  begin
    s << "b"
    raise "boom"
  rescue => e
    s << "r"
  ensure
    s << "e"
  end
  t
end

def sb36_case
  p sb36_build
end
sb36_case

# ensure_return_buf
def sb37_run(log)
  log << "start;"
  yield
  log << "ok;"
rescue => e
  log << "err;"
ensure
  log << "done"
end

def sb37_case
  a = +""
  b = a
  sb37_run(a) { 1 }
  sb37_run(a) { raise "x" }
  p b
end
sb37_case

# eq_hash_after
def sb38_case
  s = +"a"
  t = s
  h1 = s.hash
  s << "b"
  p s == "ab", t == "ab", "ab" == t, t.eql?("ab"), s.hash == "ab".hash, h1 == s.hash
  p t <=> "ab", t =~ /b/, t.start_with?("a"), t.include?("b")
  p [t] == ["ab"]
end
sb38_case

# freeze_alias
def sb39_case
  s = +"a"
  t = s
  t.freeze
  p s.frozen?
  begin
    s << "x"
  rescue FrozenError => e
    puts e.class
  end
  p s, t
end
sb39_case

# freeze_then_append
def sb40_case
  s = +"a"
  s.freeze
  begin
    s << "b"
  rescue => e
    puts e.class, e.message
  end
  p s
end
sb40_case

# from_call
def sb41_case
  s = "abc".upcase
  t = s
  s << "d"
  x = [1, 2].join(",")
  y = x
  x << "!"
  p t, y
end
sb41_case

# group_tally
def sb44_case
  a = +"k"
  b = a
  rows = [a, +"z"]
  rows.each { |r| r << "!" }
  p rows.map { |r| r.size }
  p rows.each_with_object({}) { |r, h| h[r] = r.size }
  p b
end
sb44_case

# hash_key
def sb45_case
  buf = +"a"
  t = buf
  h = {}
  h[buf] = 1
  buf << "x"
  p h.keys
  p h[buf]
  p h["a"]
  p h.key?("ax")
  p t
end
sb45_case

# hash_key_only
def sb46_case
  buf = +"a"
  t = buf
  h = {}
  h[buf] = 1
  buf << "x"
  p h[buf], h["a"], h.key?("a"), h.size, t
  g = { buf => 2 }
  buf << "y"
  p g["ax"], g[t], g.fetch("ax", 0)
end
sb46_case

# hash_value
def sb47_case
  buf = +"a"
  h = { k: buf }
  h[:k] << "x"
  puts buf
  buf << "y"
  puts h[:k]
end
sb47_case

# hash_value_idx
def sb48_case
  buf = +"a"
  h = { k: buf }
  h[:k] << "x"
  puts buf
  buf << "y"
  puts h[:k]
  h[:j] = +"j"
  h.each_value { |v| v << "!" }
  puts h[:j], buf
end
sb48_case

# heredoc
def sb49_case
  s = +<<~T
    hello
  T
  t = s
  s << "world\n"
  print t
end
sb49_case

# identity
def sb50_case
  s = +"a"
  t = s
  s << "b"
  p t.equal?(s), s.to_s.equal?(s), s.itself.equal?(t), (+s).equal?(s)
  p s.object_id == t.object_id
  u = s.dup
  p u.object_id == s.object_id, u == s, u.eql?(s), u.hash == s.hash
end
sb50_case

# impure_before_buf
def sb51_note(buf, x) = (buf << x).size

def sb51_case
  a = +"a"
  b = a
  puts sb51_note(a, "1"), b, sb51_note(a, "2")
end
sb51_case

# interp
def sb52_case
  s = +"a"
  t = s
  i = "#{s}"
  s << "b"
  puts i, "#{t}-#{s}", "x#{t}"
  j = "#{t}"
  p j.equal?(t)
end
sb52_case

# interp_mutate_inside
def sb53_case
  s = +"a"
  t = s
  puts "#{s << "x"}#{t}"
  puts "#{t}#{s << "y"}#{t}"
end
sb53_case

# iter_array_append
def sb54_case
  rows = [+"a", +"b"]
  rows.each_with_index { |r, i| r << i.to_s; rows[0] << "!" }
  p rows[0], rows[1]
end
sb54_case

# join_sum
def sb55_case
  rows = [+"a", +"b"]
  rows.each { |r| r << "!" }
  puts rows.join(","), rows.sum { |r| r.size }, rows.include?("a!"), rows.index("b!")
  p rows
  p rows == ["a!", "b!"]
  p rows.to_s
  puts rows.inspect
end
sb55_case

# late_args
def sb56_case
  s = +"a"
  t = s
  puts t, s << "x"
  puts format("%s %s", t, s << "y")
  p t.include?(s << "b")
  p t == (s << "c")
  p t + (s << "d")
  p "abcd".index(t, (s << "!").size - 99)
end
sb56_case

# late_recv_string
def sb57_case
  s = +"a"
  t = s
  p "axb".include?(t), "ax".start_with?(t, (s << "x")), [t, s << "z"].size
end
sb57_case

# local_string_opt
def sb58_case
  rows = [+"a", +"b"]
  x = rows[0]
  y = rows.first
  x << "1"
  puts rows[0]
  rows[0] << "2"
  puts x, y
  z = rows[5]
  p z
end
sb58_case

# loop_alias_fresh
def sb59_case
  out = []
  prev = +""
  4.times do |i|
    cur = i.even? ? +"e#{i}" : prev
    cur << "."
    out << cur
    prev = cur
  end
  puts out.join(" ")
end
sb59_case

# loop_rebind
def sb60_case
  acc = []
  s = +""
  3.times do |i|
    s = +"r#{i}"
    acc << s
    s << "!"
  end
  s << "?"
  puts acc[0], acc[1], acc[2]
end
sb60_case

# loop_store
def sb61_case
  acc = []
  s = +""
  3.times do |i|
    s << i.to_s
    acc << s
  end
  puts acc[0], acc[1], acc[2]
end
sb61_case

# map_alias
def sb62_case
  rows = [+"a", +"b"]
  same = rows.map { |r| r }
  same[0] << "1"
  puts rows[0]
  up = rows.map { |r| r.upcase }
  up[0] << "2"
  puts rows[0], up[0]
end
sb62_case

# method_append
def sb63_add(s)
  s << "!"
end

def sb63_case
  s = +"a"
  t = s
  sb63_add(s)
  sb63_add(t)
  p s, t
end
sb63_case

# method_append_ret
def sb64_add(s)
  s << "!"
  s
end

def sb64_case
  s = +"a"
  t = sb64_add(s)
  t << "?"
  p s, t, s.equal?(t)
end
sb64_case

# method_default_arg
def sb65_app(s = +"d")
  t = s
  s << "x"
  t
end

def sb65_case
  p sb65_app
  p sb65_app
  a = +"a"
  p sb65_app(a), a
end
sb65_case

# method_keep
class Sb66Keeper
  def initialize
    @kept = []
  end

  def keep(s)
    @kept << s
  end

  def all = @kept
end
k = Sb66Keeper.new
s = +"a"
t = s
k.keep(s)
s << "b"
p k.all, t
def sb66_case
end
sb66_case

# method_kwarg
def sb67_app(buf:, suffix: "x")
  buf << suffix
end

def sb67_case
  a = +"a"
  b = a
  sb67_app(buf: a)
  sb67_app(buf: b, suffix: "y")
  p a, b
end
sb67_case

# method_readonly
def sb68_show(s)
  puts s
  puts s.size
end

def sb68_case
  s = +"a"
  t = s
  s << "b"
  sb68_show(t)
  sb68_show("lit")
end
sb68_case

# method_return_local
def sb69_make
  s = +"m"
  t = s
  s << "1"
  t
end

def sb69_case
  x = sb69_make
  y = x
  x << "2"
  p x, y
end
sb69_case

# method_return_param
def sb70_ident(s) = s

def sb70_case
  a = +"a"
  b = sb70_ident(a)
  a << "1"
  p b, b.equal?(a)
end
sb70_case

# mixed_382
def sb71_case
  a = +"a"
  a << "1"
  s = +"s"
  t = s
  s << "2"
  a << "3"
  p a, s, t
end
sb71_case

# mixed_405
def sb72_fill(buf)
  buf << "f"
end

def sb72_fill2(buf)
  buf << "g"
end

def sb72_case
  a = +"a"
  sb72_fill(a)
  s = +"s"
  t = s
  sb72_fill2(s)
  sb72_fill(a)
  p a, s, t
end
sb72_case

# mixed_405_min
def sb73_fill(buf)
  buf << "f"
end

def sb73_case
  a = +"a"
  sb73_fill(a)
  s = +"s"
  t = s
  sb73_fill(s)
  sb73_fill(a)
  p a, s, t
end
sb73_case

# multi_assign
def sb74_case
  a, b = +"x", +"y"
  c = a
  a << "1"
  b << "2"
  p a, b, c
end
sb74_case

# multi_assign_same
def sb75_case
  s = +"q"
  a, b = s, s
  a << "1"
  p a, b, s
end
sb75_case

# multi_return
def sb76_two
  a = +"a"
  b = a
  return a, b
end

def sb76_case
  x, y = sb76_two
  x << "!"
  p y
end
sb76_case

# nested
def sb77_case
  grid = [[+"a", +"b"], [+"c"]]
  grid.each { |row| row.each { |c| c << "!" } }
  puts grid[0][0], grid[0][1], grid[1][0]
  x = grid[1]
  x[0] << "?"
  puts grid[1][0]
end
sb77_case

# nested_method_container
def sb78_decorate(rows)
  rows.each { |r| r << ";" }
end

def sb78_build
  out = []
  3.times { |i| out << +"r#{i}" }
  out
end

def sb78_case
  rows = sb78_build
  first = rows[0]
  sb78_decorate(rows)
  puts rows.join, first
end
sb78_case

# obj_id_stable
def sb79_case
  s = +"a"
  t = s
  i1 = s.object_id
  s << "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  p i1 == t.object_id, i1 == s.object_id
end
sb79_case

# p_returns
def sb80_case
  s = +"a"
  t = p(s)
  s << "b"
  p t
end
sb80_case

# param_reassign
def sb81_app(buf)
  buf = buf.dup if buf.size > 2
  buf << "!"
  buf
end

def sb81_case
  a = +"a"
  b = a
  r1 = sb81_app(a)
  long = +"long"
  l2 = long
  r2 = sb81_app(long)
  p a, b, r1, long, l2, r2
end
sb81_case

# plain_into_container
def sb82_case
  name = "lit"
  names = %w[a b]
  rows = []
  rows << name
  rows << names[0]
  rows.each { |r| r << "!" }
  p name, names[0], names[1]
  puts rows.join(",")
end
sb82_case

# plus_equal
def sb83_case
  s = +"a"
  t = s
  s += "x"
  p t, s, s.equal?(t)
  s << "y"
  p t, s
end
sb83_case

# puts_array
def sb84_case
  rows = [+"a", +"b"]
  rows.each { |r| r << "!" }
  puts rows
  print rows, "\n"
  p rows.first, rows.last
end
sb84_case

# reader_method_mutates
$sb85_log = [] #: Array[String]
def sb85_note(buf, s)
  buf << s
  buf.size
end

def sb85_case
  a = +"a"
  b = a
  p b.center(sb85_note(a, "bc") + 4, "*")
  p b.ljust(sb85_note(a, "d") + 2, ".") + b
  p "#{b}#{sb85_note(a, "e")}#{b}"
  puts b, sb85_note(a, "f"), b
end
sb85_case

# replace_clear
def sb86_case
  s = +"abc"
  t = s
  snap = s.dup
  s.replace("z")
  p t, snap
  s << "1"
  p t
  s.clear
  p t, s.empty?
  s << "new"
  p t
end
sb86_case

# return_in_array
def sb87_pair
  s = +"a"
  [s, s]
end

def sb87_case
  a, b = sb87_pair
  a << "x"
  p b
end
sb87_case

# safe_nav
def sb88_case
  s = +"a"
  t = s
  t&.<<("b")
  p s
  x = s&.size
  p x
end
sb88_case

# select_alias
def sb89_case
  rows = [+"a", +"bb", +"c"]
  short = rows.select { |r| r.size == 1 }
  short.each { |r| r << "!" }
  puts rows[0], rows[1], rows[2]
end
sb89_case

# self_assign_plus
def sb90_case
  s = +"a"
  t = s
  s = s + "b"
  s << "c"
  u = s
  s << "d"
  p s, t, u
end
sb90_case

# shovel_into_literal_method
def sb91_greeting = "hi"
def sb91_fresh = +"hi"

def sb91_case
  a = sb91_greeting
  a << "!"
  b = sb91_greeting
  c = sb91_fresh
  d = c
  c << "?"
  p a, b, d
end
sb91_case

# snapshot_freeze_table
def sb92_case
  s = +"abc"
  t = s
  a = s.strip
  a.freeze
  b = s.strip
  p b.frozen?, s.frozen?, t.frozen?
  s << "d"
  p t, a
end
sb92_case

# snapshot_share
def sb93_case
  s = +"abc"
  t = s
  a = s + ""
  b = s[0..]
  c = s * 1
  d = s.center(1)
  e = s.sub("zzz", "y")
  f = s.byteslice(0, 3)
  g = s.slice(0, 3)
  h = s.chomp
  a.freeze
  p b.frozen?, c.frozen?, d.frozen?, e.frozen?, f.frozen?, g.frozen?, h.frozen?, t.frozen?
  p a.equal?(b), b.equal?(c), a.equal?(t)
  s << "X"
  p t, a, b, c, d, e, f, g, h
end
sb93_case

# snapshot_then_382
def sb94_case
  s = +"  abc  "
  t = s
  a = t.strip
  a << "X"
  s << "Y"
  b = t.upcase
  b << "Z"
  p a, b, t
end
sb94_case

# str_new
def sb95_case
  s = String.new
  t = s
  s << "a"
  u = String.new("x")
  v = u
  u << "y"
  w = String.new("")
  z = w
  w << "c"
  p t, v, z
end
sb95_case

# swap
def sb96_case
  a = +"a"
  b = +"b"
  k = a
  a, b = b, a
  a << "1"
  b << "2"
  p a, b, k
end
sb96_case

# ternary_fresh
def sb97_case
  c = ARGV.empty?
  s = c ? +"a" : +"b"
  t = s
  s << "x"
  p t
end
sb97_case

# to_s_self
def sb98_case
  s = +"a"
  t = s.to_s
  u = s.to_str
  v = s.itself
  w = s.freeze if false
  s << "b"
  p t, u, v
end
sb98_case

# truthiness
def sb99_case
  s = +"a"
  t = s
  s << "b"
  puts "t" if t
  puts "n" unless t
  puts(t ? 1 : 2)
  puts(!t)
  puts(t && t.size)
  i = 0
  i += 1 while t.size + i < 5
  p i, t.nil?
  x = t&.size
  p x
end
sb99_case

# uminus
def sb100_case
  s = +"a"
  t = s
  u = -s
  s << "b"
  p t, u, u.frozen?, s.frozen?
end
sb100_case

# uplus
def sb101_case
  s = +"a"
  t = +s
  t << "b"
  p s, t, t.equal?(s)
end
sb101_case

# uplus_frozen
def sb102_case
  s = "a".freeze
  t = +s
  u = t
  t << "b"
  p s, t, u, t.equal?(s)
end
sb102_case

# version_locals
def sb103_case
  c = ARGV.empty?
  s = +"a"
  t = s
  s = +"b" if c
  s << "x"
  p s, t
end
sb103_case

# view_dup_append
def sb104_twice(x)
  y = x.dup
  y << y
  y
end

def sb104_case
  a = "ab".dup
  s = +"s"
  t = s
  s << "x"
  p sb104_twice(a), sb104_twice(t), a, t
end
sb104_case

# view_identity
def sb105_case
  a = +"plain"
  s = +"s"
  t = s
  u = t
  u = a
  s << "x"
  p u, u.equal?(a), t
end
sb105_case

# while_alias
def sb106_case
  bufs = []
  i = 0
  while i < 3
    b = +"b#{i}"
    bufs << b
    i += 1
  end
  j = 0
  while j < 3
    bufs[j] << "!"
    j += 1
  end
  puts bufs.join(" ")
  last = bufs[2]
  last << "?"
  puts bufs[2]
end
sb106_case

# append_untyped_argument
class Sb107ToStr
  def to_str = "ts"
end

def sb107_show(xs)
  s = +""
  t = s
  xs.each do |x|
    begin
      s << x
    rescue => e
      s << "[" << e.class.to_s << ": " << e.message << "]"
    end
  end
  t
end

def sb107_case
  vals = ["a", 66, -1, 0x110000, 0xD800, 0x10FFFF, nil, :sym, 1.5, Sb107ToStr.new] #: Array[untyped]
  p sb107_show(vals)
end
sb107_case

# hash_literal_key_late
def sb108_case
  a = +"k"
  b = a
  h = { a => 1, "z" => (b << "!").size, b => 2 }
  p h, h.keys
end
sb108_case

# user_method_named_like_fresh_returns_param
class Sb109Keep
  def strip(s) = s
end

def sb109_case
  k = Sb109Keep.new
  s = +"a"
  x = k.strip(s)
  x << "b"
  p s, x.equal?(s)
end
sb109_case

# override_bound_after_walk
class Sb110Base
  def add(b) = b << "1"
end

class Sb110Sub < Sb110Base
  def add(b) = b << "2"
end

class Sb110K
  def run(o, s) = o.add(s)
  def both(s) = run(Sb110Base.new, s)
end

def sb110_case
  k = Sb110K.new
  s = +"a"
  t = s
  k.both(s)
  k.run(Sb110Sub.new, s)
  p t
end
sb110_case

# user_inspect_literal_is_new
class Sb111Foo
  def inspect = "foo"
end

def sb111_case
  t = Sb111Foo.new.inspect
  t << "?"
  p t
end
sb111_case
