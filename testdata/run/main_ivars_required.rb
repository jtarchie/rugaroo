# main is one object in every file: a required file and the program share its ivars (decision 667).
require "erb"
require_relative "main_ivars/store"
@conf = { a: 1 }
p lib_conf[:a]
lib_add(2)
p @from_lib
begin
  raise "x"
rescue => @err
  puts "in"
end
def last_err = @err&.message
p last_err
begin
  Integer("z")
rescue TypeError
  p 1
rescue ArgumentError => @err
end
p last_err, @err.class
@page_title = "T"
def page_title = @page_title.upcase
puts ERB.new("<%= @page_title %>-<%= page_title %>").result(binding)
