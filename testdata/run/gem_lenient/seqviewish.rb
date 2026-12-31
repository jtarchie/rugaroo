# Blocks passed to a Range or an Enumerator only the run knows, by a name only the run knows (decision 302).
module Seqviewish
  NAMES = %i[each each_entry each_with_index reverse_each each_slice each_cons cycle count find reject select drop_while take_while sort_by max_by each_with_object inject].freeze
  ARGS = { each_slice: [2], each_cons: [2], cycle: [2], each_with_object: [:memo], inject: [0] }.freeze

  def self.seen(x)
    NAMES.map do |m|
      got = []
      out = x.public_send(m, *ARGS[m]) { |a, b| got << [a, b]; got.size }
      left = x.public_send(m, *ARGS[m]) { |a| break [:left, a] }
      why = begin
        x.public_send(m, *ARGS[m]) { |a| raise ArgumentError, a.inspect }
      rescue ArgumentError => e
        e.message
      end
      [m, got, out.equal?(x) ? :self : out, left, why]
    end
  end

  # a slice is the block's own Array, and an Array's Enumerator reads what the block appends
  def self.grown(list)
    got = []
    list.each.each_slice(2) do |s|
      list << 9 if got.empty?
      s << 0
      got << s
    end
    got
  end

  def self.returned(x)
    x.public_send(:each) { |a| return a }
    :never
  end
end
