# liquid's `context.invoke(filter_name, output, *filter_args)`: the arguments before a splat land by position.
class Splatish
  def render(name, input, pad = "")
    "#{name}:#{input}#{pad}"
  end

  def direct
    render(:up, "x")
  end
end

class Splatcall
  def run(target, extra)
    target.render("down", *extra)
  end
end
