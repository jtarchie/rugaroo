# trace: a traced gem requires every file of one of its directories by absolute name, as regexp_parser does (decision 615)
# load_path: gem_trace_globs/lib
require "globbish"

p Globbish::ALL.sort # sorted: a computed name with a literal prefix loads before one without, whatever the order written
