# frozen_string_literal: true

# Methods whose define_method block changes a local of the class body, as Roda's roda_method_name does (decision 611).
module Countish
  module ClassMethods
    num = 0
    lock = Mutex.new
    define_method(:next_name) { |suffix| :"_c_#{suffix}_#{lock.synchronize { num += 1 }}" }
    define_method(:names_made) { num }
    define_method(:lock_free?) { !lock.locked? }

    first = nil
    define_method(:first_seen) { |x| first ||= x }

    a = 1
    b = 10
    define_method(:swap) do
      a, b = b, a
      [a, b]
    end
    define_method(:scale) { |big| a *= big ? 3 : 2 }

    %i[left right].each do |side|
      hits = 0
      define_method(:"hit_#{side}") { hits += 1 }
      define_method(:"#{side}_hits") { hits }
    end
  end

  class Base
    extend ClassMethods
    # at load: the counter starts the program where boot left it
    BOOT = [next_name("boot"), next_name("boot")].freeze
    hit_left
  end
end
