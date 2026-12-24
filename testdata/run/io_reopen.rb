# rbs_inline: enabled

# IO#reopen (decision 592): dup2 onto the stream's descriptor, so Kernel output, $stdout.flush and children follow it.
require "tmpdir"

Dir.mktmpdir do |d|
  z = File.join(d, "z.log")
  log = File.open(z, "wb")
  log.print "AAA\n"
  orig = $stdout.dup
  $stdout.reopen(log)
  puts "BBB"
  system("echo child")
  $stdout.flush
  $stdout.reopen(orig)
  log.print "CCC\n"
  log.close
  p File.read(z)

  pth = File.join(d, "p.log")
  File.write(pth, "old content here\n")
  $stdout.reopen(pth)
  puts "new"
  $stdout.reopen(orig)
  p File.read(pth)

  q = File.join(d, "q.log")
  $stdout.reopen(q, "a")
  puts "q1"
  $stdout.reopen(orig)
  $stdout.reopen(q, "a")
  puts "q2"
  $stdout.reopen(orig)
  p File.read(q)

  r = File.join(d, "r.log")
  e = $stderr.dup
  $stderr.reopen(r, "w")
  warn "warned"
  system("echo cerr 1>&2")
  $stderr.reopen(e)
  p File.read(r)

  File.write(File.join(d, "in.txt"), "line one\nline two\n")
  $stdin.reopen(File.join(d, "in.txt"))
  p gets
  p $stdin.read
  p orig.fileno > 2, $stdout.fileno
end
puts "done"
