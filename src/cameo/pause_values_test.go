package cameo

import "testing"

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
