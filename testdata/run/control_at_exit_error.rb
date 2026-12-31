# rbs_inline: enabled
# $! in an at_exit handler is what ended the program, with its cause (decision 103).
at_exit { puts "ended by #{$!.inspect}, cause #{$!&.cause.inspect}" }

def fail_inner = raise(ArgumentError, "inner")

begin
  raise "first"
rescue RuntimeError
  fail_inner
end
