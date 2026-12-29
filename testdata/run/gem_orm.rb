# gem: gem_orm/lib
# load_path: gem_orm/lib
require "clonish"
require "missish"
require "fetchish"
require "eachish"
require "opish"
require "buildish"
require "poolish"
require "rescuish"
require "mergish"
require "yieldish"
require "runclassish"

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

p Rescuish::Db.new.go(1) { |x| x + 1 }, Rescuish::Db.new.go(1) { raise ArgumentError }, Rescuish::Db.new.go(2) { raise KeyError }
begin
  Rescuish::Db2.new.go(1) { raise IOError, "no" }
rescue IOError => e
  p e.message
end

rdb = Runclassish::Db.new
puts rdb.dataset.sql, rdb.dataset.loud?
rdb.extend_datasets(Runclassish::Loud)
rds = rdb.dataset
puts rds.sql, rds.loud?, rds.class.equal?(rdb.dataset_class), rds.is_a?(Runclassish::MockDs), rds.is_a?(Runclassish::Loud)
p rds.class.superclass, rds.class.include?(Runclassish::Loud), Runclassish::MockDs.include?(Runclassish::Loud)
rex = Runclassish::Ds.new(rdb, { a: 1 }).with_extend(Runclassish::Loud)
puts rex.sql, rex.loud?, rex.frozen?, rex.db.equal?(rdb), rex.class.superclass

Yieldish.infl { |x| p x }
p Yieldish.infl
begin
  Yieldish::Db.after
rescue ArgumentError => yerr
  p yerr.message
end
Yieldish::Db.after { |db| p [:a, db] }
Yieldish::Db.after { |db| p [:b, db] }
Yieldish::Db.hook.call(3)
p Yieldish::Db.connect(4).n, Yieldish::Db.connect(5) { |d| d.n + 1 }
ydb = Yieldish::Db.new(1) { |x| p x.n }
p ydb.size, ydb.fill, ydb.bump, ydb.fill, ydb.quiet, ydb.fill

mds = Mergish::Ds.new({})
puts mds.from(:a, :b).sql
puts mds.from(:a, "z").sql
puts mds.plain(:c).sql
p mds.from.opts
