require "tmpdir"
require "tempfile"

d = Dir.mktmpdir("t")
ENV["TMPDIR"] = nil
ENV["TMP"] = d
ENV["TEMP"] = File.join(d, "missing")
p Dir.tmpdir == d
ENV["TMP"] = File.join(d, "missing")
ENV["TEMP"] = d
p Dir.tmpdir == d
ENV["TMPDIR"] = ""
ENV["TMP"] = d
p Dir.tmpdir == d
ENV["TMPDIR"] = nil
x = Dir.mktmpdir("t")
p File.dirname(x) == d
Dir.rmdir(x)
t = Tempfile.new("t")
p File.dirname(t.path.to_s) == d
t.close
t.unlink
Dir.rmdir(d)
