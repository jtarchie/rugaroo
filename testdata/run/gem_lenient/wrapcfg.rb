class Wrapcfg
  def initialize(hash)
    @hash = hash
  end

  def each(&block)
    @hash.each(&block)
  end
end

class Wrapcheck
  def initialize(config)
    @config = config
    @seen = []
  end

  attr_reader :seen

  def validate
    check(@config)
  end

  def check(hash, parent = nil)
    hash.each do |key, value|
      check(value, key) if value.is_a?(Hash)
      next unless value.is_a?(String)

      @seen << "#{parent}/#{key}=#{value}"
    end
  end
end
