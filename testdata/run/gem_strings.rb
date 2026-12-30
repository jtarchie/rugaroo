# gem: gem_strings/lib
# load_path: gem_strings/lib
# A String a gem makes or changes is one object for everyone who holds it (decision 618).
require "sharing"
require "reading"
require "holding"
def show(name)
  puts "#{name}: #{yield.inspect}"
rescue StandardError, NotImplementedError => e
  puts "#{name}: #{e.class}"
end
show("param") { Sharing::Sql.new.param }
show("ivar") { Sharing::Sql.new.ivar }
show("array") { Sharing.array }
show("hash") { Sharing.hash }
show("block") { Sharing.block_in }
show("bang") { s = +"aXa"; Sharing.bang(s); s }
show("replace") { s = +"old"; Sharing.replace(s); s }
show("alias") { Sharing.alias(+"s") }
show("dup") { Sharing.dupd(+"s") }
show("send") { s = +"s"; Sharing.send_it(s); s }
show("key") { Reading.key }
show("eq") { Reading.eq }
show("classes") { Reading.classes }
show("text") { Reading.text }
show("lists") { Reading.lists }
show("numbers") { Reading.numbers }
show("freezing") { Reading.freezing }
show("each") { Reading.each_way }
puts Reading.make("put")
print Reading.make("a"), "\n"
removed = +"for=x"
p Sharing.cut(removed), removed
held_a = +"WITH "
Holding::Sql.new({ append: held_a }).run
p held_a
held_b = +"b"
Holding::Sql.new(append: held_b).run
p held_b
held_c = +"c"
Holding::Sql.kw(out: held_c, x: 1)
p held_c
held_d = +"d"
Holding::Sql.rest(held_d, +"z")
p held_d
held_e = +"e"
Holding::Sql.list([held_e])
p held_e
held_f = +"f"
Holding::Sql.deep({ a: { b: held_f } })
p held_f
held_g = +"g"
held_o = { append: held_g }
Holding::Sql.new(held_o).run
p held_g
held_h = +"e"
Holding.list([held_h])
p held_h
held_i = +"f"
Holding.deep({ a: { b: held_i } })
p held_i
