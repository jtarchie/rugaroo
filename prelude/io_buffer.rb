# rbs_inline: enabled

# bytes in an Array a buffer shares with its slices; a map reads the file once, so SHARED writes never reach it, nor `for`'s writes its String
class IO
  class Buffer
    include Comparable

    class LockedError < RuntimeError; end
    class AllocationError < RuntimeError; end
    class AccessError < RuntimeError; end
    class InvalidatedError < RuntimeError; end
    class MaskError < ArgumentError; end

    EXTERNAL = 1
    INTERNAL = 2
    MAPPED = 4
    FILE = 16 # private in MRI: names a file mapping in to_s
    SHARED = 8
    LOCKED = 32
    PRIVATE = 64
    READONLY = 128
    LITTLE_ENDIAN = 4
    BIG_ENDIAN = 8
    HOST_ENDIAN = 4
    NETWORK_ENDIAN = 8

    #: () -> Integer
    def self.__page_size = %x{ Integer(os.Getpagesize()) }

    PAGE_SIZE = __page_size
    DEFAULT_SIZE = PAGE_SIZE > 65_536 ? PAGE_SIZE : 65_536

    # the bytes a buffer and its slices share; a resize or free swaps a buffer onto another one
    class Memory
      # @rbs @bytes: Array[Integer]

      #: (Array[Integer]) -> void
      def initialize(bytes)
        @bytes = bytes
      end

      #: () -> Array[Integer]
      def bytes = @bytes
    end

    # @rbs @mem: Memory?
    # @rbs @off: Integer
    # @rbs @size: Integer
    # @rbs @flags: Integer
    # @rbs @source: IO::Buffer?
    # @rbs @locked: bool

    #: (?Integer, ?Integer?) -> void
    def initialize(size = DEFAULT_SIZE, flags = nil)
      raise ArgumentError, "Size can't be negative!" if size.negative?
      raise ArgumentError, "Flags can't be negative!" if flags && flags.negative?

      @mem = nil
      @off = 0
      @size = 0
      @flags = 0
      @source = nil
      @locked = false
      return if size.zero?

      f = flags || (size >= PAGE_SIZE ? MAPPED : INTERNAL)
      raise AllocationError, "Could not allocate buffer!" if f & (MAPPED | INTERNAL) == 0

      __alloc(size, f)
    end

    #: (Integer, Integer) -> void
    def __alloc(size, flags)
      @mem = Memory.new(Array.new(size, 0))
      @off = 0
      @size = size
      @flags = flags
    end

    #: (Memory?, Integer, Integer, Integer, IO::Buffer?) -> void
    def __set(mem, off, size, flags, source)
      @mem = mem
      @off = off
      @size = size
      @flags = flags
      @source = source
    end

    #: () -> Memory?
    def __mem = @mem

    #: () -> Integer
    def __off = @off

    #: () -> Integer
    def __flags = @flags

    #: () -> IO::Buffer?
    def __source = @source

    # `for` without a block (decision 12's `_enum` twin)
    #: (String) -> IO::Buffer
    def self.__for_enum(string)
      b = new(0)
      b.__set(Memory.new(string.bytes), 0, string.bytesize, EXTERNAL | READONLY, nil)
      b
    end

    # the block form frees the buffer after; its writes stay in the buffer, since a caller's String cannot be mutated through a parameter (decision 382)
    #: [T] (String) { (IO::Buffer) -> T } -> T
    def self.for(string)
      b = __for_enum(string)
      b.__set(b.__mem, 0, string.bytesize, string.frozen? ? EXTERNAL | READONLY : EXTERNAL, nil)
      begin
        yield b
      ensure
        b.free
      end
    end

    # @binary
    #: (Integer) { (IO::Buffer) -> void } -> String
    def self.string(size)
      raise ArgumentError, "negative string size (or size too big)" if size.negative?
      raise LocalJumpError, "no block given" unless block_given?

      b = new(0)
      mem = Memory.new(Array.new(size, 0))
      b.__set(mem, 0, size, EXTERNAL, nil)
      begin
        yield b
      ensure
        b.free
      end
      mem.bytes.pack("C*")
    end

    #: (File, ?Integer?, ?Integer, ?Integer) -> IO::Buffer
    def self.map(file, size = nil, offset = 0, flags = 0)
      raise ArgumentError, "Size can't be zero!" if size&.zero?
      raise ArgumentError, "Size can't be negative!" if size&.negative?
      raise ArgumentError, "Offset can't be negative!" if offset.negative?

      total = File.size(file.path)
      raise ArgumentError, "Invalid negative or zero file size!" if total <= 0
      raise ArgumentError, "Size can't be larger than file size!" if size && size > total

      n = size || total - offset
      data = File.binread(file.path).byteslice(offset, n) || ""
      f = MAPPED | FILE | (flags & READONLY)
      f |= flags & PRIVATE == 0 ? EXTERNAL | SHARED : PRIVATE
      b = new(0)
      b.__set(Memory.new(data.bytes), 0, n, f, nil)
      b
    end

    #: () -> Integer
    def size = @size

    #: () -> bool
    def null? = @mem.nil?

    #: () -> bool
    def empty? = @size.zero?

    #: () -> bool
    def external? = @flags & EXTERNAL != 0

    #: () -> bool
    def internal? = @flags & INTERNAL != 0

    #: () -> bool
    def mapped? = @flags & MAPPED != 0

    #: () -> bool
    def shared? = @flags & SHARED != 0

    #: () -> bool
    def private? = @flags & PRIVATE != 0

    #: () -> bool
    def readonly? = @flags & READONLY != 0

    #: () -> bool
    def locked? = @locked

    # a slice stays valid while its source still holds the same bytes and covers its range
    #: () -> bool
    def valid?
      src = @source
      return true unless src

      m = @mem
      sm = src.__mem
      return false unless m && sm && m.equal?(sm)

      @off + @size <= src.__off + src.size
    end

    #: () -> void
    def __check_valid
      raise InvalidatedError, "Buffer has been invalidated!" unless valid?
    end

    #: [T] () { () -> T } -> T
    def locked
      raise LockedError, "Buffer already locked!" if @locked

      @locked = true
      begin
        yield
      ensure
        @locked = false
      end
    end

    #: () -> IO::Buffer
    def free
      raise LockedError, "Buffer is locked!" if @locked

      __set(nil, 0, 0, 0, nil)
      self
    end

    #: () -> IO::Buffer
    def transfer
      raise LockedError, "Cannot transfer ownership of locked buffer!" if @locked

      b = IO::Buffer.new(0)
      b.__set(@mem, @off, @size, @flags, @source)
      __set(nil, 0, 0, 0, nil)
      b
    end

    #: (Integer) -> IO::Buffer
    def resize(size)
      raise LockedError, "Cannot resize locked buffer!" if @locked
      raise ArgumentError, "Size can't be negative!" if size.negative?
      raise AccessError, "Cannot resize external buffer!" if external? && !@mem.nil?
      return free if size.zero?

      m = @mem
      if m.nil?
        __alloc(size, size >= PAGE_SIZE ? MAPPED : INTERNAL)
        return self
      end

      # in place, as MRI's realloc: a slice still inside the new size stays valid
      bytes = m.bytes
      bytes.pop(bytes.size - size) if bytes.size > size
      (size - bytes.size).times { bytes << 0 }
      @size = size
      keep = @flags & READONLY
      keep |= @flags & (MAPPED | FILE | PRIVATE) if RUBY_PLATFORM.include?("linux") || private?
      @flags = keep | (keep & MAPPED == 0 ? INTERNAL : 0)
      self
    end

    #: () -> Array[Integer]
    def __mem_bytes
      m = @mem
      raise InvalidatedError, "Buffer has been invalidated!" unless m

      m.bytes
    end

    #: (?Integer, ?Integer?) -> IO::Buffer
    def slice(offset = 0, length = nil)
      raise ArgumentError, "Offset can't be negative!" if offset.negative?
      raise ArgumentError, "The given offset is bigger than the buffer size!" if offset > @size

      n = length || @size - offset
      raise ArgumentError, "Length can't be negative!" if n.negative?
      raise ArgumentError, "Specified offset+length is bigger than the buffer size!" if offset + n > @size

      b = IO::Buffer.new(0)
      b.__set(@mem, @off + offset, n, @flags & READONLY, @source || self)
      b
    end

    # @binary
    #: (?Integer, ?Integer?, ?Encoding) -> String
    def get_string(offset = 0, length = nil, encoding = Encoding::BINARY)
      __check_valid
      raise ArgumentError, "The given offset is bigger than the buffer size!" if offset > @size

      n = length || @size - offset
      raise ArgumentError, "Specified offset+length is bigger than the buffer size!" if offset + n > @size
      return "".force_encoding(encoding) if @mem.nil?

      (__mem_bytes[@off + offset, n] || []).pack("C*").force_encoding(encoding)
    end

    #: (String, ?Integer, ?Integer?, ?Integer) -> Integer
    def set_string(string, offset = 0, length = nil, source_offset = 0)
      __check_valid
      raise AccessError, "Buffer is not writable!" if readonly?

      n = length || string.bytesize - source_offset
      raise ArgumentError, "Specified offset+length is bigger than the buffer size!" if offset + n > @size

      bytes = __mem_bytes
      src = string.bytes
      n.times { |i| bytes[@off + offset + i] = src[source_offset + i] || 0 }
      n
    end

    #: (?Integer, ?Integer, ?Integer?) -> IO::Buffer
    def clear(value = 0, offset = 0, length = nil)
      raise AccessError, "Buffer is not writable!" if readonly?

      n = length || @size - offset
      bytes = __mem_bytes
      n.times { |i| bytes[@off + offset + i] = value & 0xff }
      self
    end

    #: (?Symbol, ?Integer, ?Integer?) -> Array[Integer]
    def values(type = :U8, offset = 0, count = nil)
      raise ArgumentError, "Unsupported buffer type: #{type}" unless type == :U8 || type == :S8

      bytes = __mem_bytes
      n = count || @size - offset
      Array.new(n) do |i|
        v = bytes[@off + offset + i] || 0
        type == :S8 && v > 127 ? v - 256 : v
      end
    end

    # ponytail: blockless only, an Array of [offset, value] pairs (each(:U8).all? { }); a block form kept every untyped `each` call's late block arm (errPruneIncomplete)
    #: (?Symbol, ?Integer, ?Integer?) -> Array[Array[Integer]]
    def each(type = :U8, offset = 0, count = nil)
      values(type, offset, count).each_with_index.map { |v, i| [offset + i, v] }
    end

    #: (Symbol, Integer) -> Integer
    def get_value(type, offset) = values(type, offset, 1)[0] || 0

    #: (Symbol, Integer, Integer) -> Integer
    def set_value(type, offset, value)
      raise ArgumentError, "Unsupported buffer type: #{type}" unless type == :U8 || type == :S8
      raise AccessError, "Buffer is not writable!" if readonly?

      __mem_bytes[@off + offset] = value & 0xff
      offset + 1
    end

    # each byte combined with the mask's byte at the same index, the mask repeating
    #: (IO::Buffer) { (Integer, Integer) -> Integer } -> Array[Integer]
    def __masked(mask)
      raise MaskError, "Zero-length mask given!" if mask.size.zero?

      m = mask.values
      values.each_with_index.map { |v, i| yield(v, m[i % m.size] || 0) & 0xff }
    end

    #: (Array[Integer]) -> IO::Buffer
    def __internal(bytes)
      b = IO::Buffer.new(0)
      b.__set(Memory.new(bytes), 0, bytes.size, INTERNAL, nil)
      b
    end

    #: (Array[Integer]) -> IO::Buffer
    def __store(bytes)
      raise AccessError, "Buffer is not writable!" if readonly?

      mb = __mem_bytes
      bytes.each_with_index { |v, i| mb[@off + i] = v }
      self
    end

    #: (IO::Buffer) -> IO::Buffer
    def &(mask) = __internal(__masked(mask) { |a, b| a & b })

    #: (IO::Buffer) -> IO::Buffer
    def |(mask) = __internal(__masked(mask) { |a, b| a | b })

    #: (IO::Buffer) -> IO::Buffer
    def ^(mask) = __internal(__masked(mask) { |a, b| a ^ b })

    #: () -> IO::Buffer
    def ~ = __internal(values.map { |v| ~v & 0xff })

    #: (IO::Buffer) -> IO::Buffer
    def and!(mask) = __store(__masked(mask) { |a, b| a & b })

    #: (IO::Buffer) -> IO::Buffer
    def or!(mask) = __store(__masked(mask) { |a, b| a | b })

    #: (IO::Buffer) -> IO::Buffer
    def xor!(mask) = __store(__masked(mask) { |a, b| a ^ b })

    #: () -> IO::Buffer
    def not! = __store(values.map { |v| ~v & 0xff })

    #: (IO::Buffer, ?Integer, ?Integer?, ?Integer) -> Integer
    def copy(source, offset = 0, length = nil, source_offset = 0)
      set_string(source.get_string, offset, length, source_offset)
    end

    # MRI's 4.0 argument order: length first, then offset; a length of 0 writes to the end
    #: (IO | File, ?Integer?, ?Integer) -> Integer
    def write(io, length = nil, offset = 0)
      n = length.nil? || length.zero? ? @size - offset : length
      io.write(get_string(offset, n))
    end

    #: (IO::Buffer) -> Integer
    def <=>(other) = get_string <=> other.get_string

    #: () -> String
    def to_s
      return "#<IO::Buffer 0x0000000000000000+0 NULL>" if @mem.nil?

      names = { EXTERNAL => "EXTERNAL", INTERNAL => "INTERNAL", MAPPED => "MAPPED", FILE => "FILE", SHARED => "SHARED",
                PRIVATE => "PRIVATE", READONLY => "READONLY" }.filter_map { |bit, name| name if @flags & bit != 0 }
      names << "SLICE" if @source
      head = format("#<IO::Buffer 0x%016x+%d", ((@mem.object_id & 0xffffffffff) << 4) + @off, @size)
      names.empty? ? "#{head}>" : "#{head} #{names.join(" ")}>"
    end

    #: () -> String
    def inspect = to_s
  end
end
