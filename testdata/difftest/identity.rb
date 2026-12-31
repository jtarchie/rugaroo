# Set#& took its order from the wrong side, but only in a program that calls compare_by_identity (#327).

# case: & on two sets
r = Set[4, 3, 9]
p(r & Set[1, 2, 3, 4])
p r

# case: compare_by_identity on a hash
h = {}.compare_by_identity
h[[1]] = 1
p h.size
