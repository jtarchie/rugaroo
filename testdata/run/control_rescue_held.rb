# An object raised that was made elsewhere: every rescue records its backtrace, one that only reads it too (decision 343).
err = RuntimeError.new("held")
begin; raise err; rescue => e; puts e.message; end
bt = err.backtrace
p bt && bt.size
b = RuntimeError.new("held")
begin
  raise b
rescue => q
  puts q.message
end
p err == b, [err] == [b]

ERR = ArgumentError.new("const")
def go
  raise ERR
rescue ArgumentError => e
  e.message
end
p go
o = ArgumentError.new("const")
p ERR == o, [ERR, 1] == [o, 1]
begin
  Integer("z")
rescue ArgumentError => e
  puts "#{e}"
end
