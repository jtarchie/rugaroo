class Narrowish
  def fold(items, extra)
    out = []
    items.each do |k, v|
      next unless v.is_a?(Hash)

      if extra.key?(k)
        v = mix(v, extra[k])
      end
      out << width(v)
    end
    out
  end

  def mix(base, over)
    over.is_a?(Hash) ? base.merge(over) : over
  end

  def width(value)
    value.size
  end
end
