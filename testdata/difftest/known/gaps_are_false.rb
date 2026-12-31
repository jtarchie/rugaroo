# ruby: \bnil\b
# rugaroo: false
# when: \] = |\.insert\(
# why: decision 7: an Array of booleans fills a gap with false, not nil
r = [true]
r[3] = true
p r
