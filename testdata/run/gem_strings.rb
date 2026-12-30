# gem: gem_strings/lib
# load_path: gem_strings/lib
# A String a gem makes or changes is one object for everyone who holds it (decision 618).
require "sharing"
require "reading"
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
