# frozen_string_literal: true

class TracedJob
  include Sidekiq::Job
  sidekiq_options queue: "low", retry: 2

  def perform(name)
    puts "hello #{name}"
  end
end
