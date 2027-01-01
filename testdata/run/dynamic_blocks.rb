require "json"
require "set"
d = JSON.parse('{"h":{"a":1,"b":2},"l":[3,1,2],"s":"xyz","n":null,"deep":[[1,2],[3,4]],"f":1.5}')
p d["h"].map { |k, v| [k, v * 2] }.to_h
p d["h"].select { |k, v| v > 1 }, d["h"].reject { |k, v| v > 1 }
p d["h"].transform_values { |v| v + 1 }, d["h"].to_h { |k, v| [v, k] }
p d["h"].sum { |_, v| v }, d["h"].min_by { |_, v| v }, d["h"].any? { |k, v| v == 2 }
p d["h"].each_with_object({}) { |(k, v), acc| acc[v] = k }
p d["h"].sort_by { |k, v| -v }, d["h"].find { |k, v| v == 2 }
p d["h"].each_with_index.map { |(k, v), i| "#{k}#{v}#{i}" }
d["h"].each_pair { |k, v| print k, v }
d["h"].each_key { |k| print k }
puts
p d["l"].sort { |a, b| b <=> a }, d["l"].max_by { |x| -x }, d["l"].partition { |x| x > 1 }
p d["l"].each_cons(2).map { |a, b| b - a }, d["l"].inject { |a, b| a * b }, d["l"].zip([1, 2, 3]).map { |a, b| a + b }
p d["l"].map!(&:to_s), d["l"]
p d["l"].delete_if { |x| x == "1" }, d["l"]
p d["l"].each_slice(2) { |x| p x }
p d["deep"].map { |a, b| a + b }, d["deep"].map { |r| r.map { |x| x * x } }, d["deep"].each { |a, b| print a, b }
p d["s"].each_char.map { |c| c.upcase }, d["s"].gsub(/y/) { |m| m * 2 }, d["s"].tr("x", "y")
d["s"].each_char { |c| print c, "-" }
puts
p d["f"].then { |x| x * 2 }, d["l"].tap { |x| p x.size }
p d["l"].each_with_index.select { |x, i| i.even? }
p d["l"].detect { |x| x == "zzz" }, d["l"].none? { |x| x.empty? }, d["l"].index { |x| x == "2" }
begin
  d["n"].each { |x| p x }
rescue NoMethodError => e
  puts e.message
end
begin
  d["n"].map { |x| p x }
rescue NoMethodError => e
  puts e.message
end
r = d["deep"].each do |a, b|
  next if a == 1
  break a if b == 4
end
p r
w = d["deep"].map do |a, b|
  break "out" if a == 3
  a
end
p w
def look(xs, k) #: (untyped, untyped) -> untyped
  xs.each do |x|
    return x if x == k
  end
  nil
end
p look(d["l"], "2"), look(d["l"], "9")
total = 0
d["h"].each { |k, v| total += v }
p total
1.upto(2) { |i| d["l"].each { |x| next if x == "3"; puts "#{i}#{x}" } }
x = d["l"].each
p x.next
p d["l"].cycle.first(3), d["l"].lazy.map { |q| q + "!" }.first(1)
p d["l"].each_entry.to_a, d["h"].filter_map { |k, v| k if v > 1 }, d["h"].group_by { |k, v| v.odd? }
p d["h"].count { |k, v| v > 0 }, d["h"].flat_map { |k, v| [k] * v }, d["h"].partition { |k, v| v > 1 }
p d["h"].delete_if { |k, v| v == 1 }, d["h"]

d = JSON.parse('{"posts":[{"id":1,"tags":["a","b"]},{"id":2,"tags":[]}],"n":3}')
d["posts"].each { |x| puts x["id"] }
p d["posts"].map { |x| x["tags"].size }
p d["posts"].select { |x| x["tags"].any? }.map { |x| x["id"] }
p d["posts"].sum { |x| x["id"] }
d.each { |k, v| puts "#{k}=#{v.class}" }
p d["posts"].flat_map { |x| x["tags"].map { |t| t.upcase } }
p d["posts"].each_with_index.map { |x, i| [i, x["id"]] }
p d["posts"].find { |x| x["id"] == 2 }["id"], d["posts"].sort_by { |x| -x["id"] }.first["id"]
d["n"].times { |i| print i }
puts
p d["posts"].each_with_object([]) { |x, acc| acc << x["id"] }
p d["posts"].map(&:size), d["posts"].reduce(0) { |a, x| a + x["id"] }
r = d["posts"].each { |x| break x["id"] * 10 if x["id"] > 1 }
p r
def first_id(posts) = posts.each { |x| return x["id"] }
p first_id(d["posts"])
begin
  d["n"].each { |x| p x }
rescue NoMethodError => e
  puts e.message
end
d["posts"].each do |x|
  next if x["id"] == 1
  x["tags"].push("z").map! { |t| t * 2 }
end
p d["posts"]
n = 0
d["posts"].each { |x| n += x["id"] }
p n
p d["posts"].group_by { |x| x["id"].odd? }.keys
p d["posts"].each_slice(1).to_a.size
u = [1] #: untyped
u.each { |x| puts x }
n3 = [[1]] #: Array[untyped]
n3[0].each { |x| puts x }
def dynb_index_sum(x)
  x.each_with_index.sum { |y, i| i }
end
p dynb_index_sum(u)
t3 = JSON.parse("[3]")[0]
t3.times { |i| puts i }
