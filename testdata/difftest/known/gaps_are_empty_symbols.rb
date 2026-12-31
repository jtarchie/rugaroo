# ruby: \bnil\b
# rugaroo: :""
# when: \] = |\.insert\(
# why: decision 7: an Array of Symbols fills a gap with :"", not nil
r = [:a]
r[3] = :b
p r
