# trace: liquid builds its filter classes at run time (decisions 296, 331)
# Mutable Strings beside the unmodified liquid gem (decision NNN, §3.2 and §11): the gem takes a copy, never the String.
require "liquid"

# The copies the seam asks for, of a template source and of a value.
src = +"Hi {{ who }}"
al = src
al << "!"
who = +"Bo"
w2 = who
w2 << "b"
t = Liquid::Template.parse(src.dup)
puts t.render("who" => who.dup)
al << "?"
puts src

# Rendered rows appended to a shared output buffer: nothing mutable goes in.
row = Liquid::Template.parse("<li>{{ item }}</li>\n")
out = +"<ul>\n"
page = out
%w[pen ink pad].each { |item| page << row.render("item" => item).to_s }
out << "</ul>\n"
puts out
