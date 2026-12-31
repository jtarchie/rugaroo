package compiler

import (
	"context"
	"os"
	"strings"
	"testing"
)

// A String that can only be ASCII is the same in every encoding a program gives it: nothing to warn of (decision 657).
func TestNoEncodingWarningForASCII(t *testing.T) {
	const src = `require "base64"
require "digest"
b = "\u00e9".b
p [b].pack("m"), [b].pack("H*"), b.unpack1("H*")
p Digest::SHA256.hexdigest(b), Base64.strict_encode64(b)
hex = b.bytes.map { |x| x.to_s(16) }.join
p hex, [hex].first(1), hex == "\u00e9"
x = "abc".b
p [x].first(1), x == "\u00e9", [x].include?("\u00e9")
h = { "abc".b => 1 }
h["\u00e9"] = 2
p h.size
y = ARGV.empty? ? "abc".b : "\u00e9"
p y.length, y == "\u00e9"
buf = String.new
buf << "\u00e9"
p b.chars.first(4).map(&:ord).inspect, b.chars.filter_map(&:ord).inspect, { b => 1 }.size
bin = "\\u00e9".b
other = bin
other.force_encoding("UTF-8")
p bin.length, other.length
p buf.length, buf == "\u00e9", [buf].uniq
`
	_, warnings, err := CompileWithWarnings(context.Background(), os.DirFS("../.."), "main.rb", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range warnings {
		if strings.Contains(w, "decision 657") || strings.Contains(w, "decision 352") {
			t.Errorf("a warning about a String that is ASCII, or text: %s", w)
		}
	}
}
