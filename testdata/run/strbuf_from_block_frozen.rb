# frozen_string_literal: true

# A frozen literal out of a catch stays frozen (decision 619).
s = catch(:x) { "b" }
begin
  s << "c"
rescue FrozenError => e
  puts e.message
end
u = catch(:x) { +"b" }
u << "c"
p s, u
