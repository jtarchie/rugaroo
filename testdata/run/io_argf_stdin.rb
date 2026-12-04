# rbs_inline: enabled

# stdin: "x\ny\nz\n"

# IO#lineno counts $stdin.gets (ruby/spec core/io, #49)
p $., $stdin.gets, $stdin.lineno, $.
$stdin.lineno = 5
p $stdin.lineno

# With ARGV empty at the first read, ARGF is stdin, named "-".
p gets, $.
p ARGF.filename
p ARGF.readlines
p gets

# ARGF is typed where the type graph reads it: a method given ARGF.read's lines takes Array[String] (decision 557)
def argf_widths(grid) = grid.each_with_index.sum { |line, y| line.size + y }
p argf_widths(ARGF.read.lines(chomp: true))

# $. is the last read's line number (decision 425); English.rb names it $NR and $INPUT_LINE_NUMBER
require "English"
p $NR, $INPUT_LINE_NUMBER

# $. can be assigned, as its lineno setter: an Integer, a Float truncated
$. = 123.5
p $.
ln_set = ($. = 7)
p ln_set, $NR
