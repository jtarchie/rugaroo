# rbs_inline: enabled

# Kernel#system, backticks, %x() and $? (decision 97). stdout is flushed before each spawn, as MRI does.
print "a"
system("echo b")
r = system("true")
p r, $?&.exitstatus
r = system("false")
p r, $?&.exitstatus
r = system("nonexistent_cmd_xyz")
p r, $?&.exitstatus
p system("echo", "x y", "$HOME")
out = `echo hi`
p out, $?&.success?
name = "there"
p `echo hi #{name} | tr a-z A-Z`
p %x(printf "%s" a b)
out = `exit 3`
p out, $?&.exitstatus
st = $?
p st.to_s.sub(/\d+/, "N"), st.class if st
begin
  `nonexistent_cmd_xyz`
rescue SystemCallError => e
  p e.class, e.message
end

# Redirections (decision 591): an unsynced File's buffered data lands after the child's, as in MRI.
log = File.open("process_system_unsync.log", "wb")
log.print "AAA\n"
system("echo BBB", out: log)
log.print "CCC\n"
log.close
p File.read("process_system_unsync.log")
File.delete("process_system_unsync.log")
system("echo to-stdout 1>&2", err: :out)
system("echo to-null 1>&2", err: [:child, :out], out: File::NULL)
print "x"
pid = spawn("echo spawned")
Process.wait(pid)
