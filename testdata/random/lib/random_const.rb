require "securerandom"

# const_set of a computed name: the value cannot be compiled in, so naming the constant is a compile error (decision 626)
module RandomConst
  %w[ONE TWO].each { |name| const_set(name, SecureRandom.hex) }
end
