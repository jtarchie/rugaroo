module Blk
  def self.a(lines) = lines.map { |l| l.split(":", 3)[0, 2] }.reject { |file, *_| file =~ /x/ }
  def self.b(lines) = lines.map { |l| l.split(":", 3)[0, 2] }.map { |file, line| "#{file}/#{line}" }
  def self.c(lines) = lines.map { |l| l.split(":", 3)[0, 2] }.select { |file, *rest| rest.first == "2" }
end

module Enc
  def self.force(data, encoding = Encoding::UTF_8)
    if data.respond_to? :force_encoding
      data.force_encoding(encoding).encode!
    elsif data.respond_to? :each_value
      data.each_value { |v| force(v, encoding) }
    end
    data
  end
end

module Mrg
  def self.opts(o)
    options = Hash === o ? o.dup : {}
    options = { img: "'self'", font: "x" }.merge options
    s = options.fetch(:session) { false }
    options[:without] = !s
    options[:reaction] ||= :drop
    options
  end
end

module Red
  def self.total(x) = x.map(&:bytesize).reduce(0, :+).to_s
  def self.join(x) = x.inject(:+)
end

class Meth
  def self.dbl(x) = x * 2
  def self.a(*codes) = codes.flat_map(&method(:Array))
  def self.b(xs) = xs.map(&method(:dbl))
  def self.c(xs) = xs.map(&method(:Integer))

  def self.g(*codes, &block)
    args = [1]
    codes = codes.flat_map(&method(:Array))
    codes << 9 if codes.empty?
    codes.each { |c| args << c }
    args.size
  end

  def trip(x) = x * 3
  def e(xs) = xs.map(&method(:trip))
  def f(xs, o) = xs.map(&o.method(:trip))
end
