module GjBell
  def self.ring(who, times:, note:) = puts("#{who} rings #{times[:count]} #{note}")
end

class GjClock
  CHIME = lambda { |hour:, count:, loud: 5, **rest|
    GjBell.ring("clock #{hour} #{loud} #{rest}", times: { count: count }, note: "ding")
  }
  WALL = new

  def parts = { hands: 2, chime: GjClock::CHIME }
end
