# defined? of what only the run knows, and super past repeated parameters (decision 672)

$glob = 1
p defined?($glob), defined?(($glob))
def later = defined?($later)
p later
$later = 2
p later
def set = $inner ||= 5
p defined?($inner)
set
p defined?($inner), $inner
$left, $right = 1, 2
p defined?($left), defined?($right), $left + $right
$maybe = nil #: Integer?
p defined?($maybe), defined?($never), defined?($stdout)
p "both" if defined?($glob) && $glob == 1

# A protected method is defined only where it may be called
class Account
  def ask(other) = defined?(other.balance)
  def mine = [defined?(self.balance), defined?(balance)]
  protected def balance = 2
end

# inherits the right to call it
class Savings < Account
  def ask_up(other) = defined?(other.balance)
end

# has no right to
class Stranger
  def ask(other) = defined?(other.balance)
end
account = Account.new
p defined?(account.balance), account.ask(Account.new), account.mine, Savings.new.ask_up(account), Stranger.new.ask(account)

# A bare super passes each `_` its own argument
class Pair
  def initialize(left, right, options) = @all = [left, right, options]
  attr_reader :all

  def swap(left, right) = [right, left]
end

# names neither
class Quiet < Pair
  def initialize(_, _, options)
    super
    @options = options
  end

  def swap(_, _) = super
end
p Quiet.new(1, "two", { c: 3 }).all, Quiet.new(1, 2, {}).swap(:a, :b)
