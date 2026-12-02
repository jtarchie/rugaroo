module Kernel
  protected def kp = :kp
end
k = Kernel
k = nil if ARGV.size > 99
p k.method_defined?(:kp)
p Kernel.method_defined?(:kp)
