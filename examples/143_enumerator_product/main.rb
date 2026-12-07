# Enumerator::Product: every combination of sizes, colors and fits, walked lazily.
sizes = %w[S M L]
colors = %i[red blue]
fits = 1..2

catalog = Enumerator.product(sizes, colors, fits)
puts "#{catalog.size} variants"
catalog.each do |size, color, fit|
  puts "#{size}-#{color}-fit#{fit}"
end

# An endless range stays lazy: take only what is asked for.
tickets = Enumerator.product(1.., %w[A B])
puts tickets.first(5).map { |n, row| "#{row}#{n}" }.join(" ")
