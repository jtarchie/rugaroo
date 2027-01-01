# This line, and those like it, put the String below further into this file than main.rb is long.
# This line, and those like it, put the String below further into this file than main.rb is long.
# This line, and those like it, put the String below further into this file than main.rb is long.
# This line, and those like it, put the String below further into this file than main.rb is long.
# This line, and those like it, put the String below further into this file than main.rb is long.
# This line, and those like it, put the String below further into this file than main.rb is long.
# This line, and those like it, put the String below further into this file than main.rb is long.
# This line, and those like it, put the String below further into this file than main.rb is long.
def enc_pick(n) = n.positive? ? "h\u00e9".encode("ISO-8859-1") : "h\u00e9"
enc_s = enc_pick(ARGV.size)
puts enc_s.length
