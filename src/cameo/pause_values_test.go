package cameo

import (
	"fmt"
	"testing"

	"github.com/cameo-lang/cameo/src/cameopb"
	"google.golang.org/protobuf/proto"
)

// An instance of a built-in value class goes through a dump and through
// Marshal as the value it is.
func TestBuiltInValuesAreCarriedAcrossAPauseAndThroughMarshal(t *testing.T) {
	for _, c := range []struct{ library, value string }{
		{"pathname", `Pathname.new("/a")`},
		{"pathname", `{"k" => [Pathname.new("/a")]}`},
		{"date", `Date.new(2026, 1, 2)`},
		{"date", `DateTime.new(2026, 1, 2, 3)`},
		{"uri", `URI("http://a/b")`},
		{"uri", `URI("mailto:a@b.c")`},
		{"bigdecimal", `BigDecimal("1.5")`},
		{"matrix", `Matrix[[1, 2]]`},
		{"matrix", `Vector[1]`},
		{"ipaddr", `IPAddr.new("10.0.0.1")`},
		{"digest", `Digest::SHA256.new.update("a")`},
		{"digest", `Digest::SHA2.new(512)`},
		{"set", `[Encoding::UTF_8, Encoding::UTF_8 == "".encoding]`},
		{"benchmark", `Benchmark::Tms.new(1.0)`},
		{"csv", `CSV.parse("a", converters: ->(v, info) { info })`},
	} {
		head := "require \"" + c.library + "\"\nrequire \"marshal\"\nx = " + c.value + "\n"
		paused := head + "Test.pause\np x\n"
		before, after, _ := resumed(t, paused)
		if got, want := before+after, whole(t, paused); got != want {
			t.Errorf("%s: resumed printed %q, a whole run %q", c.value, got, want)
		}
		if got := whole(t, head+"p Marshal.load(Marshal.dump(x)) == x\n"); got != "true\n" {
			t.Errorf("%s: loaded from Marshal it is equal: %q", c.value, got)
		}
	}
}

func TestAMethodSpecIsCarriedAcrossAPauseAndThroughMarshal(t *testing.T) {
	head := `
require "marshal"
class A
  def f(x, y = :s, a: 1, b: [:t]) = x
end
spec = Cameo::Reflect.on_method(A, :f)
`
	use := "p x, x.name, x.owner == A, x.parameters, x.arg_names, x.kw_names, x.defaults\n"
	for _, src := range []string{
		head + "x = spec\nTest.pause\n" + use,
	} {
		before, after, _ := resumed(t, src)
		if got, want := before+after, whole(t, src); got != want {
			t.Errorf("resumed printed %q, a whole run %q", got, want)
		}
	}
	// Marshal.load reads a Symbol as a String; the names of a MethodSpec
	// are Symbols again.
	got := whole(t, head+"x = Marshal.load(Marshal.dump(spec))\np x.name, x.owner == A, x.kw_names\n")
	if want := ":f\ntrue\n[:a, :b]\n"; got != want {
		t.Errorf("loaded from Marshal: %q, want %q", got, want)
	}
}

// A default the envelope cannot carry, a lambda, is left out of the
// MethodSpec it carries, rather than failing the pause.
func TestAMethodSpecLeavesOutADefaultTheEnvelopeCannotCarry(t *testing.T) {
	got := whole(t, `
require "marshal"
class A
  def f(cb: -> { 1 }, n: 2) = cb
end
x = Marshal.load(Marshal.dump(Cameo::Reflect.on_method(A, :f)))
p x.kw_names, x.defaults
`)
	if want := "[:cb, :n]\n{n: 2}\n"; got != want {
		t.Errorf("loaded from Marshal: %q, want %q", got, want)
	}
}

// A message may be written by anyone: one that holds other than what the
// class saves is refused, and no read of the loaded value panics.
func TestAForgedBuiltInValueIsRefused(t *testing.T) {
	// forged loads an Object of the class whose fields are the values.
	forged := func(library, class string, values ...*cameopb.Value) string {
		state, err := proto.Marshal(&cameopb.Value{Kind: &cameopb.Value_List{List: &cameopb.List{Items: values}}})
		if err != nil {
			t.Fatal(err)
		}
		data, err := proto.Marshal(&cameopb.Value{Kind: &cameopb.Value_Object{Object: &cameopb.Object{Class: class, Message: state}}})
		if err != nil {
			t.Fatal(err)
		}
		literal := ""
		for _, b := range data {
			literal += fmt.Sprintf("\\x%02x", b)
		}
		return whole(t, "require \"marshal\"\nrequire \""+library+"\"\nbegin\n  Marshal.load(\""+literal+"\".b)\n  puts \"loaded\"\nrescue ArgumentError\n  puts \"refused\"\nend\n")
	}
	number := func(n int64) *cameopb.Value { return &cameopb.Value{Kind: &cameopb.Value_IntValue{IntValue: n}} }
	bytes := func(n int) *cameopb.Value {
		return &cameopb.Value{Kind: &cameopb.Value_BytesValue{BytesValue: make([]byte, n)}}
	}
	text := &cameopb.Value{Kind: &cameopb.Value_StringValue{StringValue: ""}}
	// An address longer than its family's, which to_s would panic on.
	if got := forged("ipaddr", "IPAddr", number(2), bytes(5), bytes(4), text); got != "refused\n" {
		t.Errorf("IPAddr of a 5-byte IPv4 address: %q", got)
	}
	for _, c := range [][2]string{
		{"pathname", "Pathname"}, {"date", "Date"}, {"uri", "URI::HTTP"}, {"ipaddr", "IPAddr"},
		{"bigdecimal", "BigDecimal"}, {"matrix", "Matrix"}, {"matrix", "Vector"}, {"digest", "Digest::SHA2"},
		{"benchmark", "Benchmark::Tms"}, {"csv", "CSV::FieldInfo"},
	} {
		for _, values := range [][]*cameopb.Value{nil, {number(1)}, {number(1), number(1)}} {
			if got := forged(c[0], c[1], values...); got != "refused\n" {
				t.Errorf("%s of %d numbers: %q", c[1], len(values), got)
			}
		}
	}
}
