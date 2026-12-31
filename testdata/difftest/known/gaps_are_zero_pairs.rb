# ruby: \bnil\b
# rugaroo: [:"", 0]
# when: \] = |\.insert\(
# why: decision 7: an Array of pairs fills a gap with a pair of its members' own fillers, not nil
r = [[:a, 0]]
r[2] = [:a, 0]
p r
