# A top-level def reads and writes main's instance variables, as the script's statements do (decision 667).

# y7
@y7_count = 0
@y7_names = []
@y7_opts = { v: 1 }
def y7_inc(by = 1) = @y7_count += by
def y7_add(n) = @y7_names << n
3.times { y7_inc }
y7_inc(5)
y7_add("x")
y7_add("y")
p @y7_count, @y7_names.map(&:upcase), @y7_opts[:v]
@y7_count += 1
puts "#{@y7_count} #{@y7_names.join(",")}"

# t2
def t2_cached = (@t2_c ||= yield)
p t2_cached { 1 }
p t2_cached { 2 }

# t3
@t3_names = []
def t3_add(n) = @t3_names << n
t3_add("a")
t3_add("b")
p @t3_names, @t3_names.size

# t7
def t7_hit(k) = (@t7_memo ||= {})[k] ||= k.size
p t7_hit("ab"), t7_hit("abc")
p @t7_memo
def t7_conf = @t7_conf
p t7_conf
@t7_conf = { "a" => 1 }
p t7_conf["a"]
@t7_total = 0
def t7_add(n)
  @t7_total += n
  yield @t7_total if block_given?
end
t7_add(3) { |t| p t }
t7_add(4)
p @t7_total, defined?(@t7_zip), defined?(@t7_total)
@t7_name, @t7_age = "x", 3
def t7_show = "#{@t7_name} #{@t7_age}"
p t7_show
@t7_s = +""
def t7_w(x) = @t7_s << x
t7_w("a")
t7_w("b")
p @t7_s
def t7_user = (@t7_user ||= "u" if @t7_total > 1)
p t7_user
def t7_later = @t7_late.nil?
p t7_later
@t7_late = 5
p t7_later

# t11
def t11_reset = (@t11_a, @t11_b = 1, [])

def t11_push(*xs, k: 0, &blk)
  xs.each { |x| @t11_b << x + k }
  @t11_b.map!(&blk) if blk
  @t11_a += 1
end
t11_reset
t11_push(1, 2, k: 3)
t11_push(5) { |x| x * 2 }
p @t11_a, @t11_b
@t11_c = @t11_a + 1
p @t11_c
@t11_b = nil
p @t11_b&.size
@t11_a -= 1 while @t11_a > 0
p @t11_a
case @t11_a
when 0 then puts "zero"
end
for @t11_i in 1..3 do end
def t11_i = @t11_i
p t11_i

# t15
def t15_fib(n)
  @t15_memo ||= {}
  return n if n < 2

  @t15_memo[n] ||= t15_fib(n - 1) + t15_fib(n - 2)
end
p t15_fib(40)
def t15_db
  @t15_db ||= begin
    puts "open"
    { users: ["a"] }
  end
end
p t15_db[:users].size
p t15_db.keys
# @t15_rbs (Integer) -> Integer
def t15_scaled(n)
  @t15_scale = 3 unless @t15_scale
  n * @t15_scale
end
p t15_scaled(2)
def t15_opt(name, default: nil) = (@t15_opts ||= {}).[](name)
p t15_opt(:a)
def t15_each_seen
  (@t15_seen ||= [1, 2]).each { |x| yield x }
end
t15_each_seen { |x| p x }
p @t15_seen
puts [3, 1].sort_by { |x| -t15_scaled(x) }.inspect
at_exit { puts "bye #{@t15_scale}" }

# y1
def y1_reset = (@y1_a, @y1_b = 1, [])
def y1_push(x) = @y1_b << x
y1_reset
y1_push(1)
p @y1_b
@y1_b = nil
p @y1_b&.size

# y5
def y5_reset = @y5_b = [1]
def y5_peek = @y5_b
p y5_peek
y5_reset
p y5_peek
def y5_peek2 = @y5_z
def y5_zset = @y5_z = 5
p y5_peek2
p y5_peek2.nil?
y5_zset
p y5_peek2 + 1

# y8
def y8_start = @y8_t = 10
def y8_left = @y8_t - 1
y8_start
p y8_left
def y8_nope = @y8_u.size
def y8_setu = @y8_u = "abc"
begin
  y8_nope
rescue NoMethodError => e
  puts e.message
end
y8_setu
p y8_nope

# a block given to a def that only yields, and ivars only a block or a required name writes
def blk_run_it
  yield
end
@blk_reached = nil
blk_run_it do
  @blk_reached = true
end
p @blk_reached
[1, 2].each { |i| @blk_sum = (@blk_sum || 0) + i }
p @blk_sum
