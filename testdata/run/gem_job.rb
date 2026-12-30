# trace: shapes easypost, faraday-retry and sidekiq-status use, which a Sidekiq job needs (decision 624)
# load_path: gem_job/lib
require "gj_struct"
require "gj_override"
require "gj_merge"
require "gj_services"
require "gj_block_value"
require "gj_matcher"
require "gj_clock"

puts "-- a class on a memberless Struct subclass"
r = GjRetry.from({ wait: 3 })
p r, r.max, r[:wait], r[:max], r.keys, r.to_a, r.is_a?(GjOpts), r.is_a?(Struct), r.members
p GjRetry.from(7).max, GjRetry.superclass.superclass, GjRetry.new(1, 2) == GjRetry.new(1, 2)
n = GjNamed.new("bo")
p n, n.name, n[:name], GjNamed.superclass
begin
  n[:zip]
rescue NameError => e
  puts e.message
end
r.show

puts "-- an override whose result nobody reads"
p GjStack.new.push(1).total, GjMulti.new.push("a", key: :b).push("c", key: :d).total

puts "-- merge of another value type"
p GjPage.render("p", ink: "black"), GjPrinter.new.job.call(:t, { "a" => "b" }, nil), GjPrinter.new.job.call(:t, { "a" => "b" }, "black")
p([GjPage, GjStamp.new].map { |o| GjPrinter.new.pass_on(o, { ink: 3, layout: { a: 1 } }) })

puts "-- ivars named as their method is"
c = GjSvc::Client.new("k")
puts c.address.hi, c.api_key.hi
p c.instance_variables

puts "-- a block's value through other blocks"
p GjStore.read("a"), GjStore.adapter { |s| s.size }, GjStore.tried { |s| s }, GjStore.tried { raise IOError }
GjStore.each_twice { |x| puts x }

puts "-- computed rescue matchers"
m = GjMatcher.new([ArgumentError, "KeyError"], :eval_block)
p m.run { raise ArgumentError, "a" }, m.run { raise KeyError, "k" }, m.run { 1 }
p GjMatcher.new([IOError], :one_method).run { raise IOError, "io" }
[[m, "never"], [GjMatcher.new([], :not_a_module), "x"]].each do |matcher, text|
  matcher.run { raise ArgumentError, text }
rescue StandardError => e
  p e
end

puts "-- a constant keyword lambda, and an instance made in its class body"
cb = GjClock::WALL.parts[:chime]
cb.call(hour: 1, count: 2)
cb.call(hour: 1, count: 2, loud: 3, more: 4)
begin
  cb.call(count: 1)
rescue ArgumentError => e
  puts e.message
end
