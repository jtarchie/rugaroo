# Throws the compiler does not see by tag: the catch stays untyped and keeps the Float (decision 666).
def toss(tag, v) = throw(tag, v)
x = catch(:a) { toss(:a, 1.5); 2 }
p x
t = 1
t += catch(:b) { send(:throw, :b, 2.5); 1 }
p t
