# rugaroo -trace (decision 296): requires nothing itself, so the program's load list is its own.
$__rugaroo_trace_started = []
$__rugaroo_trace_preloaded = $LOADED_FEATURES.dup # an .rb feature added later but never compiled was pushed by the program: a shim's mark (decision 404)
$__rugaroo_trace_evals = {} # "E\tcaller path:line\teval's file\tbase64 source" of each instance_eval of a String, "C\t..." of each class_eval
$__rugaroo_trace_pid = $$
TracePoint.new(:script_compiled) do |tp|
  if tp.eval_script.nil?
    $__rugaroo_trace_started << tp.instruction_sequence.path
  elsif (kind = { "BasicObject#instance_eval" => "E", "Module#module_eval" => "C", "Module#class_eval" => "C" }[caller_locations(1, 1)&.first&.label]) # the kinds compiled where they run (decisions 374, 664)
    $__rugaroo_trace_evals["#{kind}\t#{tp.path}:#{tp.lineno}\t#{tp.instruction_sequence.path}\t#{[tp.eval_script].pack("m0")}"] = true
  end
end.enable

at_exit do
  out = ENV.fetch("RUGAROO_TRACE_OUT", nil)
  next unless out && $$ == $__rugaroo_trace_pid # a forked child exits through here too

  loaded = ($__rugaroo_trace_started & $LOADED_FEATURES) +
           ($LOADED_FEATURES - $__rugaroo_trace_started).reject { |f| f.end_with?(".rb") && !$__rugaroo_trace_preloaded.include?(f) }
  lines = loaded.map { |f| "F\t#{f}" }
  lines.concat($LOAD_PATH.map { |d| "L\t#{d}" })
  lines.concat($__rugaroo_trace_evals.keys)
  require "rbconfig" # after the list: a program that never loaded it still has not
  lines.concat([RbConfig::CONFIG["rubylibdir"], RbConfig::CONFIG["archdir"]].map { |d| "S\t#{d}" })
  File.write(out, lines.join("\n") + "\n")
end
