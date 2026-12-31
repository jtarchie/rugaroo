# A local that held an Array's last String and then, by `&&=`, another one: trimming it leaves the Array alone.
class Lasttokish
  def initialize(src) = @nodelist = src.split(",")

  def list = @nodelist

  def trim(other)
    prev = @nodelist.last
    prev &&= other
    prev.rstrip!
    prev
  end
end
