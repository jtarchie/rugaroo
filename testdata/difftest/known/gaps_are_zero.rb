# ruby: \bnil\b
# rugaroo: 0
# when: \] = |\.insert\(
# why: decision 7: an Array of Integers fills a gap with 0, not nil
r = [1]
r[3] = 2
p r
