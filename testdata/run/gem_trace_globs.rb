# trace: a traced gem requires every file of one of its directories by absolute name, as regexp_parser does (decision 615)
# load_path: gem_trace_globs/lib
require "globbish"

p Globbish::ALL.sort # sorted: a computed name with a literal prefix loads before one without, whatever the order written
p Globbish::Loader.new("globbish-versions").load, Globbish::Loader.untyped(["globbish", 1].first)
begin
  Globbish::Loader.new("no-such").load
rescue LoadError => e
  p e, e.path, e.cause.class
end
begin
  Globbish::Loader.untyped([nil, "x"].first)
rescue TypeError => e
  p e.class
end
