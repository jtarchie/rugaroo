class Ewish
  EXTS = ["x", ".rb"].select { |e| e.size > 5 }.freeze

  def self.pick(path)
    path.end_with?(*EXTS) ? "lib" : "src"
  end
end
