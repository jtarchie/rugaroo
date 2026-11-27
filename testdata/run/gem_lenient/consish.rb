class Consish
  def target(node, rest)
    lineage = [node, *rest]
    lineage.each_cons(2) do |current, parent|
      return current if stop?(current, parent)
    end
    lineage.last
  end

  def stop?(node, parent)
    parent.size > node.size
  end
end
