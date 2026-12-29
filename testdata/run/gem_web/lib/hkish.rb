class Hkish < Hash
  def self.[](headers)
    out = new
    headers.each { |k, v| out[k] = v }
    out
  end

  def [](key) = super(low(key))

  def []=(key, value)
    super(low(key), value)
  end

  def fetch_values(*a)
    super(*a.map! { |key| low(key) })
  end

  def key(value) = super(conv(value))

  def update(hash, &block)
    hash.each do |key, value|
      self[key] = if block_given? && include?(key)
                    block.call(key, self[key], value)
                  else
                    value
                  end
    end
    self
  end

  def transform_keys!(&block)
    super
    super(&method(:low))
  end

  private

  def low(key) = key.to_s.downcase
  def conv(v) = v.is_a?(String) ? v.to_i : v
end
