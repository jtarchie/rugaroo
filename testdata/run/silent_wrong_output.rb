# Programs that compiled and printed something else than Ruby (decision 671).

# Two literals joined with || or && are still true or false
p(true || false)
p(true && false)
p [(true && false), 1]

# `**h` of an empty Hash passes nothing, to a block, a Proc, a Method and an untyped receiver
def pass(*args, **kwargs) = yield(*args, **kwargs)
empty = {}
p(pass(**empty) { |*a| a }, pass(empty) { |*a| a }, pass(1, k: 2) { |*a| a })
any = proc { |*a| a }
p any.call(**empty), any.call(1, **empty), any.call(1, **{ k: 2 })
# takes whatever it is given
class Taker
  def rest(*args) = args
  def one(arg = :none) = arg
end

# another class with the same names, so the receiver below is untyped
class Counter
  def rest(*args) = args.size
  def one(arg = 0) = arg
end
[Taker.new, Counter.new].each do |t|
  p t.rest(**empty), t.rest(1, **empty), t.rest(x: 1, **empty), t.one(**empty), t.public_send(:rest, 2, **empty)
end
rest = Taker.new.method(:rest)
p rest.call(**empty), rest.call(1, **empty)

# nil splatted into a lone `*a` is one value; beside other targets it fills the first
*all = nil
p all
first, *others = nil
p first, others
*others, last = nil
p others, last
def wrap(x) = x ? [x] : nil
*all = wrap(nil)
p all
*all = wrap(3)
p all
found = [1].find { |x| x > 5 }
*all = found
p all
first, *others = found
p first, others

# case/in calls the subject's deconstruct once, however many patterns look at it
class Deck
  def initialize(*cards) = @cards = cards

  def deconstruct
    puts "deconstruct #{@cards.size}"
    @cards
  end
end

def hand(deck)
  case deck
  in [1, 2] then "pair"
  in [] | [_] then "small"
  in [[1, *], *more] then "nested #{more}"
  in [*, 7, *] => held if held then "seven"
  else "none"
  end
end
puts hand(Deck.new(0, 1)), hand(Deck.new(1, 2)), hand(Deck.new(5)), hand(Deck.new(Deck.new(1, 3), 4)), hand(Deck.new(6, 7, 8)), hand([6, 7])

# nil..nil shows both ends
p((nil..nil), (nil...nil), [nil..nil], (1..), (..1))
puts "#{nil..nil} #{1..} #{..1}"
