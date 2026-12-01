# rbs_inline: enabled

# Appending to a String that more than one name holds. Ruby shares the
# String object, so every holder sees the append; rugaroo makes such a
# String a mutable buffer shared by pointer and warns at each one it
# makes (decision NNN). A String nothing else holds stays a plain Go
# string.

# A page keeps its output in an attribute; helpers append to it.
class Page
  attr_reader :out

  # @rbs title: String
  def initialize(title)
    @out = +""
    @out << "<h1>" << title << "</h1>\n"
  end

  # @rbs items: Array[String]
  def list(items)
    render_list(@out, items)
    self
  end
end

# @rbs buf: String
# @rbs items: Array[String]
def render_list(buf, items)
  buf << "<ul>\n"
  items.each { |item| render_item(buf, item) }
  buf << "</ul>\n"
end

# @rbs buf: String
# @rbs item: String
def render_item(buf, item)
  buf << "  <li>" << item << "</li>\n"
end

page = Page.new("Fruit")
page.list(%w[apple pear plum])
page.out << "<p>3 kinds</p>\n"
puts page.out

# Rows of a CSV file, each a buffer appended to through the block parameter.
rows = []
3.times { |i| rows << "row#{i}" }
rows.each_with_index do |row, i|
  row << "," << (i * i).to_s
  row << ",even" if i.even?
end
rows.each { |r| r << "\n" }
csv = rows.join
puts csv

# An alias sees the append; a copy does not.
log = +"start"
alias_of_log = log
copy = log.dup
log << ";step"
puts alias_of_log
puts copy
puts log.equal?(alias_of_log)
