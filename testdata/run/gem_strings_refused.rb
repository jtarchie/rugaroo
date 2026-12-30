# gem: gem_strings/lib
# load_path: gem_strings/lib
# One String the analysis cannot share (another thread reads it) goes into the gem as a copy; the rest stay shared (decision 618).
require "holding"

shared = +"WITH "
Holding::Sql.new({ append: shared }).run
p shared
other = +"o"
Holding::Sql.kw(out: other.dup, x: 1)
Holding::Sql.new({ append: other })
p Thread.new { other.size }.value
