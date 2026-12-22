# A program's own Array#each runs for the Enumerable methods MRI does not define on Array: the index loops of decision 588 are only for the prelude's each.
$each_calls = 0 #: Integer

class Array
  #: () { (E) -> void } -> void
  def each
    $each_calls += 1
    i = 0
    while i < size
      yield fetch(i)
      i += 1
    end
  end
end

a = [1, 2, 3, 4]
r1 = a.inject(0) { |acc, x| acc + x }
r2 = a.each_with_object([]) { |x, out| out << x * 2 }
r3 = a.partition { |x| x.even? }
r4 = a.group_by { |x| x % 3 }
r5 = a.min_by { |x| -x }
n = $each_calls
p r1, r2, r3, r4, r5, n
