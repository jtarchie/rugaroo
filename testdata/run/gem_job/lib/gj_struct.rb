class GjOpts < Struct
  def self.from(h) = new.update(h)

  def update(h)
    h.each { |k, v| send(:"#{k}=", v) }
    self
  end

  def [](key)
    v = super
    v.nil? ? "none" : v
  end

  def each
    return to_enum(:each) unless block_given?

    members.each { |k| yield(k.to_sym, send(k)) }
  end

  def show
    each { |k, v| p [k, v] }
  end

  def keys = members.reject { |m| send(m).nil? }

  def inspect = "#<GjOpts #{keys.join(",")}>"
end

class GjRetry < GjOpts.new(:max, :wait)
  def max = (self[:max] == "none" ? 2 : self[:max]).to_i

  def self.from(h)
    h.is_a?(Integer) ? new(h) : super(h)
  end
end

GjNamed = GjOpts.new(:name) do
  def name = "#{self[:name]}!"
  def inspect = "N#{super}"
end
