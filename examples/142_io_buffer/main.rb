# IO::Buffer: a fixed block of bytes with views (slices) onto it, bitwise masks and file mapping.
require "tmpdir"

packet = IO::Buffer.new(8)
packet.set_string("HDR")
packet.set_value(:U8, 3, 7)
body = packet.slice(4, 4)
body.set_string("data")
puts packet.get_string.inspect
puts body.get_string.inspect
puts packet.values.inspect

mask = IO::Buffer.for("\x0F")
masked = IO::Buffer.for("ABCD") & mask
puts masked.values.inspect
puts (~IO::Buffer.for("\xF0")).get_string.unpack1("C")

path = File.join(Dir.tmpdir, "rugaroo_io_buffer_#{Process.pid}.txt")
File.write(path, "mapped contents\n")
File.open(path, "rb+") do |file|
  mapped = IO::Buffer.map(file, 6, 0, IO::Buffer::READONLY)
  puts mapped.get_string
  puts mapped.readonly?
end
File.delete(path)

reply = IO::Buffer.string(5) { |buf| buf.set_string("hello") }
puts reply

owner = IO::Buffer.new(4)
view = owner.slice(0, 2)
moved = owner.transfer
puts [owner.null?, moved.size, view.valid?].inspect
begin
  view.get_string
rescue IO::Buffer::InvalidatedError => e
  puts "#{e.class}: #{e.message}"
end
