# A class value read from a literal Array: class methods and class-making calls (#211, decision 555)
class C; def self.s = 1; end
p [Math, 1][0].sqrt(4.0)
p [IO, 1][0].const_get(:SEEK_SET)
p [Process, 1][0].const_defined?(:WNOHANG)
p [C, 1][0].class_eval { 42 }
p [C, 1][0].singleton_methods
p [Data, 1][0].define(:a).new(a: 1).a
