# trace: kramdown requires its parser and converters by computed name (decision 296)
# Mutable Strings beside the unmodified kramdown gem (decision NNN, §3.2 and §11): the gem takes a copy or a snapshot, never the String.
require "kramdown"

# The copy the seam asks for: the document is of the text at the call, and the buffer goes on growing.
buf = +"# Title\n\n"
al = buf
al << "Some *text* here.\n"
doc = Kramdown::Document.new(buf.dup)
al << "more\n"
puts doc.to_html
puts buf

# The gem's results appended to a shared page buffer: nothing mutable goes in.
page = +"<html><body>\n"
out = page
["# A\n\ntext", "# B\n\n* x\n* y"].each do |md|
  out << Kramdown::Document.new(md).to_html.to_s
end
page << "</body></html>\n"
puts page

# A gem method the walk proves a reader takes a snapshot: the name grows afterwards and the result does not.
name = +"syntax"
n2 = name
n2 << "_highlighter"
camel = Kramdown::Utils.camelize(name)
n2 << "_opts"
puts camel
puts Kramdown::Utils.snake_case(camel)
puts name
