package compiler

import (
	"strconv"
	"strings"
	"sync"
)

// coreAliases is the names MRI 4.0's core classes give one method: `==` and `hash` of a Method say so (decision 141),
// which the prelude's own defs cannot (`length` may call `size`). A line is `Class#` or `Class.`, then the groups that
// UnboundMethod#== puts together over instance_methods(false) and private_instance_methods(false).
const coreAliases = `
ARGF# each each_line, eof eof?, filename path, fileno to_i, inspect to_s, pos tell, readlines to_a
Array# [] slice, append push, collect map, collect! map!, detect find, filter select, filter! select!, find_index index, inspect to_s, length size, prepend unshift
Complex# / quo, abs magnitude, angle arg phase, conj conjugate, imag imaginary, rect rectangular
Complex. rect rectangular
Data# inspect to_s
Dir# path to_path, pos tell
Dir. delete rmdir unlink, getwd pwd
Encoding# name to_s
Enumerable# collect map, collect_concat flat_map, detect find, entries to_a, filter find_all select, include? member?, inject reduce
Enumerator# each_with_object with_object
Enumerator::ArithmeticSequence# == === eql?
Enumerator::Lazy# collect map, collect_concat flat_map, enum_for to_enum, filter find_all select
FalseClass# ^ |, inspect to_s
Fiber# inspect to_s
File. delete unlink, empty? zero?, fnmatch fnmatch?
FileTest# empty? zero?
FileTest. empty? zero?
Float# % modulo, == ===, abs magnitude, angle arg phase, fdiv quo, inspect to_s, to_i to_int
Hash# []= store, each each_pair, filter select, filter! select!, has_key? include? key? member?, has_value? value?, inspect to_s, length size, merge! update
IO# each each_line, eof eof?, fdatasync fsync, fileno to_i, isatty tty?, path to_path, pos tell
Integer# % modulo, == ===, abs magnitude, inspect to_s, next succ
Kernel# enum_for to_enum, fail raise, format sprintf, is_a? kind_of?, then yield_self
Kernel. fail raise, format sprintf
Marshal. load restore
MatchData# == eql?, captures deconstruct, length size
Method# == eql?, === [] call, inspect to_s
Module# class_eval module_eval, class_exec module_exec, inspect to_s
NilClass# ^ |
Numeric# % modulo, abs magnitude, angle arg phase, conj conjugate, imag imaginary, rect rectangular
ObjectSpace::WeakMap# each each_pair, include? key? member?, length size
Pathname# + /, == === eql?, delete unlink, to_path to_s
Pathname. getwd pwd
Proc# == eql?, === [] call yield, inspect to_s
Process# wait waitpid, wait2 waitpid2
Process. wait waitpid, wait2 waitpid2
Process::Tms. [] new
Ractor# << send, inspect to_s, receive recv
Ractor. receive recv
Ractor::Port# << send
Random::Formatter# rand random_number
Range# entries to_a, include? member?
Rational# / quo, abs magnitude
Regexp# == eql?
Regexp. escape quote
Set# & intersection, + union |, - difference, < proper_subset?, << add, <= subset?, == eql?, === include? member?, > proper_superset?, >= superset?, collect! map!, filter! select!, inspect to_s, length size
String# -@ dedup, == ===, [] slice, intern to_sym, length size, next succ, next! succ!, to_s to_str
Struct# deconstruct to_a values, filter select, inspect to_s, length size
Symbol# == ===, [] slice, id2name to_s, intern to_sym, length size, next succ
Thread# exit kill terminate, inspect to_s
Thread. fork start
Thread::Queue# << enq push, deq pop shift, length size
Thread::SizedQueue# << enq push, deq pop shift
Time# asctime ctime, day mday, dst? isdst, getgm getutc, gmt? utc?, gmt_offset gmtoff utc_offset, gmtime utc, iso8601 xmlschema, mon month, nsec tv_nsec, to_i tv_sec, tv_usec usec
Time. gm utc, local mktime
TrueClass# inspect to_s
UnboundMethod# == eql?, inspect to_s
`

// coreAlias maps `Class#name` to the first name of its group, and `Class#` itself for a class that has a line.
var coreAlias = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(coreAliases) {
		owner, groups, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		out[owner] = ""
		for group := range strings.SplitSeq(groups, ", ") {
			names := strings.Fields(group)
			for _, name := range names {
				out[owner+name] = names[0]
			}
		}
	}
	return out
})

// methodKey is what equal Methods share: MRI's == compares the definition, so an alias equals its original, in the
// class that has the def (owner, from aliasOwner) and in one that aliases or inherits it.
func (c *Compiler) methodKey(m *Method, owner *Class) string {
	base, sep := owner, "#"
	if owner.metaOf != nil {
		base, sep = owner.metaOf, "."
	}
	if m.File == nil || m.File.isPrelude() {
		name := base.RubyName
		if name == "Object" { // the prelude's Object holds Kernel's methods
			name = "Kernel"
		}
		if _, core := coreAlias()[name+sep]; core {
			if first := coreAlias()[name+sep+m.Name]; first != "" {
				return name + sep + first
			}
			return name + sep + m.Name
		}
	}
	if m.Node == nil || m.File == nil || m.Kind != kindDef && m.Kind != kindPrimitive {
		return base.RubyName + sep + m.Name
	}
	return base.RubyName + sep + "@" + m.File.Name + ":" + strconv.Itoa(m.Node.Location.StartOffset)
}

// aliasOwner is the class whose method m, found in owner, is: the one an alias of an inherited method took it from.
func aliasOwner(m *Method, owner *Class) *Class {
	for up := owner.Super; m.aliasOf != "" && m.Node != nil && up != nil; up = up.Super {
		if old := up.Methods[m.aliasOf]; old != nil && old.Node == m.Node {
			owner, m = up, old
		}
	}
	return owner
}
