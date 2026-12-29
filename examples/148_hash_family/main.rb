# frozen_string_literal: true

# A Hash subclass with subclasses of its own: settings per environment, where the parent's methods call the child's.

class Settings < Hash
  #: () -> String
  def name = "default"

  #: () -> String
  def summary
    "#{name}: #{keys.sort.map { |k| "#{k}=#{self[k]}" }.join(" ")}"
  end
end

class Production < Settings
  #: () -> void
  def initialize
    super
    self["cache"] = "on"
  end

  #: () -> String
  def name = "production"
end

class Canary < Production
  #: () -> String
  def name = "canary of #{super}"
end

all = [Settings.new, Production.new, Canary.new]
all.each_with_index do |s, i|
  s["workers"] = i + 1
  puts s.summary
end

canary = all.last
copy = canary.dup
copy["workers"] = 9
puts "#{canary["workers"]} #{copy["workers"]} #{copy.class} #{copy.is_a?(Settings)}"
