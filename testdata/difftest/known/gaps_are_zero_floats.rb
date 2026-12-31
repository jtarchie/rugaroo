# ruby: \bnil\b
# rugaroo: 0.0
# when: \] = |\.insert\(
# why: decision 7: an Array of Floats fills a gap with 0.0, not nil
r = [1.5]
r[3] = 2.5
p r
