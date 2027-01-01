class SolveEnc
  attr_reader :source

  def initialize(src)
    @source = nil
    @slice_source = nil
    self.source = src
  end

  def source=(input)
    input = input.dup if input.frozen?
    input = self.class.reenc(input)
    raise ArgumentError unless input.valid_encoding?

    @source = input.gsub("\r\n", "\n").freeze
    if !@source.ascii_only? && @source.encoding != Encoding::UTF_32LE && @source.encoding != Encoding::BINARY
      @slice_source = @source.encode(Encoding::UTF_32LE)
    end
  end

  def self.reenc(x) = x

  def slice(start, length = nil)
    if length.nil?
      if start.is_a?(::Range)
        length = start.size
        start = start.begin
      else
        length = 1
      end
    end
    if @slice_source.nil?
      @source[start, length]
    else
      @slice_source[start, length].encode(@source.encoding)
    end
  end
end
