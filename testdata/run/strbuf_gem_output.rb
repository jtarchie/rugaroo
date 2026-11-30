# gem: strbuf_gem
# load_path: strbuf_gem
# A mutable String into gem code (decision NNN, §3.2): a parameter the gem only reads takes a snapshot.
require "sb_gem"
box = SbGem::Box.new
buf = +"ab"
al = buf
p box.width(buf)
p box.shout(buf)
p box.same?(buf, "ab")
p box.via(buf)
al << "!"
p box.shout(buf)
p buf
