class Headerish < Hash
  def self.[](h) = new.merge!(h)
  def [](k) = super(k.to_s.downcase)

  def []=(k, v)
    super(k.to_s.downcase, v)
  end
  alias store []=
  def key?(k) = super(k.to_s.downcase)
  def fetch(k, *d, &b) = super(k.to_s.downcase, *d, &b)
  def delete(k) = super(k.to_s.downcase)

  def update(h, &block)
    h.each { |k, v| self[k] = block_given? && key?(k) ? block.call(k, self[k], v) : v }
    self
  end
  alias merge! update
end

class Helperish
  def initialize(h) = @h = h
  def add(x) = @h.merge!(x)
  def pair = [200, @h]

  def uri(port, tail)
    parts = [host = String.new]
    host << "http://"
    host << if port != 80
              "h:#{port}"
            else
              "h"
            end
    parts << tail.to_s
    File.join parts
  end

  def caps(re, s)
    m = re.match(s)
    re.named_captures.map { |n, ps| [n, ps.map { |i| m[i] }] }
  end

  def opts(o)
    if (ps = o[:params])
      ps = { "s" => ps } if ps.is_a?(String)
      ps.update("z" => "1")
      ps.map { |k, v| "#{k}=#{v}" }.join("&")
    end
  end
end
