# rbs_inline: enabled

# Parse Ruby with the parser gem, the one rubocop is built on: a Ragel lexer and a racc grammar, compiled from source.
require "parser/ruby33"

SOURCE = <<RUBY
# Greets someone.
class Greeter
  def greet(name, times: 2)
    puts "Héllo, \#{name}!" * times
  end
end
note = <<~E
  plain \#{1 + 2} and \\
  more
E
Greeter.new.greet("wörld") unless note.empty?
RUBY

buffer = Parser::Source::Buffer.new("greet.rb", source: SOURCE)
ast = Parser::Ruby33.new.parse(buffer)
puts ast.inspect
greeter = ast.children.first
puts "#{greeter.loc.line}-#{greeter.loc.last_line}: #{greeter.loc.expression.source.lines.first}"

begin
  broken = Parser::Ruby33.new
  broken.diagnostics.all_errors_are_fatal = true
  broken.parse(Parser::Source::Buffer.new("broken.rb", source: "def x(\n"))
rescue Parser::SyntaxError => e
  puts "#{e.diagnostic.location.line}: #{e.message}"
end
