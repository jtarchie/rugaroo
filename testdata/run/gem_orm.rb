# gem: gem_orm/lib
# load_path: gem_orm/lib
require "clonish"
require "missish"
require "fetchish"
require "eachish"
require "opish"
require "buildish"
require "poolish"

d = Clonish::MockDs.new({ a: 1 })
e = d.clone(b: 2)
p d.opts, e.opts, e.tag, e.class, d == e, d.clone.equal?(d), e.copy.opts
p Clonish::Album.new.freeze.f?, Clonish::Album.new.delete.class

p Missish::Ds.new(1).first!
begin
  Missish::Ds.new(nil).first!
rescue Missish::NoRow => err
  p err.ds.class
end
p Missish::NoRow.new("x").message

Fetchish::F.new.go(Fetchish::Cnt.new) { |x| p x.class }
p Fetchish.dups.size
Fetchish::F.new.go([{ a: 1 }]) { |x| p x }
Fetchish::F.new.go(proc { |x| { b: x } }) { |x| p x }
Fetchish::F.new.go(proc { |x| [{ c: x }] }) { |x| p x }

a = Eachish::Album.new({ name: "x" })
p a.freeze.frozen?, a.name, a.values.frozen?
b = Eachish::Album.new({ name: "y" })
p b.delete.name, b.save({ f: 1 }).frozen?
Eachish::Titles.each { |x| p x }
p Eachish::Titles.map { |x| x * 2 }, Eachish::Titles.first, Eachish::Titles.select { |x| x > 1 }, Eachish::Titles.include?(2)

f = Opish::Fn.new(:count)
puts f.*.to_s, (f * 2).to_s, f.twice(1).to_s, f.twice(2).to_s
p Opish::Pool.get("single"), Opish::Pool.get(:threaded), Opish::Pool::MAP.size, Opish::Pool::LIST

p Buildish::Ds.new.one + Buildish::Ds.new.two + Buildish::Other.new.three
p Buildish::Lib::Inf.all, Buildish::Lib::Inf2.all
p Buildish::Model.base, Buildish::Model.new.hi, Buildish::Model.stamped

p Poolish.pick(:single).new.size, Poolish.pick(:double).new.size
