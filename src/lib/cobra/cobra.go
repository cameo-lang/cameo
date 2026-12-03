// Package cobra is require "cobra": a command line declared in cameo
// (cobra.cameo) as commands, flags and arguments, which spf13/cobra
// parses. A Go program reads the same declaration as a Spec
// (cameo.Program.CommandLine), whose Cobra is the command tree.
//
// The part in cameo gets to spf13/cobra with Cameo::Cobra.parse.
package cobra

import (
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/stdlib"
	"github.com/cameo-lang/cameo/src/str"
)

// Source is the library.
//
//go:embed cobra.cameo
var Source string

// stateName is the run state (object.Context.State) that holds the Host.
const stateName = "cobra"

// Host is what a program's host says of Cobra.parse: cameo.Program sets
// it.
type Host struct {
	mu      sync.Mutex
	options Options
	// describing is set while the host reads the command line: parse then
	// keeps the Spec it is given and parses nothing.
	describing bool
	spec       *Spec
}

// HostOf is the Host of the run state, as object.Context.State keeps it.
func HostOf(state func(string, func() any) any) *Host {
	return state(stateName, func() any { return &Host{} }).(*Host)
}

// SetOptions sets what parse does.
func (h *Host) SetOptions(o Options) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.options = o
}

// Describe has parse keep the command line it is given, for Spec, in place
// of reading arguments.
func (h *Host) Describe() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.describing = true
}

// Spec is the command line parse was given since Describe.
func (h *Host) Spec() (Spec, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.spec == nil {
		return Spec{}, errors.New("the script declared no command line: it called neither Cobra.parse nor a Cobra::CLI's run")
	}
	return *h.spec, nil
}

var transport = object.NewModule("Cobra")

// Install defines Cameo::Cobra, which cobra.cameo parses with.
// lib.Install calls it once.
func Install() {
	transport.Lexical = object.CameoModule
	object.CameoModule.Consts["Cobra"] = object.ClassValue(transport)
	// parse(command, argv) returns {"help" => text}, {"error" => message},
	// or the command, its args, flags and the flags given.
	transport.DefineSingleton("parse", 2, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		spec, err := specFrom(a[0])
		if err != nil {
			return object.Value{}, ctx.Raise(object.ArgumentError, "%s", err)
		}
		argv, err := strs(a[1])
		if err != nil {
			return object.Value{}, ctx.Raise(object.TypeError, "argv: %s", err)
		}
		h := HostOf(ctx.State)
		h.mu.Lock()
		options, describing := h.options, h.describing
		if describing {
			h.spec = &spec
		}
		h.mu.Unlock()
		if describing {
			return hash("help", text("")), nil
		}
		got, help, err := spec.Parse(argv, options)
		switch {
		case err != nil:
			return hash("error", text(err.Error())), nil
		case help != "":
			return hash("help", text(help)), nil
		}
		flags := object.NewMapBuilder()
		names := make([]string, 0, len(got.Flags))
		for name := range got.Flags {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			switch v := got.Flags[name].(type) {
			case string:
				flags.Set(text(name), text(v))
			case []string:
				flags.Set(text(name), stdlib.StringList(v))
			case bool:
				flags.Set(text(name), object.Bool(v))
			default:
				flags.Set(text(name), object.Nil)
			}
		}
		return hash("command", text(got.Command), "args", stdlib.StringList(got.Args),
			"flags", object.MapValue(flags.Map()), "given", stdlib.StringList(got.Given)), nil
	})
}

func text(s string) object.Value { return object.NewString(s, str.UTF8) }

// hash is a Hash of the String keys and values that pairs alternates.
func hash(pairs ...any) object.Value {
	b := object.NewMapBuilder()
	for i := 0; i < len(pairs); i += 2 {
		b.Set(text(pairs[i].(string)), pairs[i+1].(object.Value))
	}
	return object.MapValue(b.Map())
}

// specFrom reads a Spec from a Hash as Cobra::Command#to_h makes it.
func specFrom(v object.Value) (Spec, error) {
	m, ok := v.AsMap()
	if !ok {
		return Spec{}, fmt.Errorf("a command is a Hash, as Cobra::Command#to_h makes it, not %s", stdlib.KindName(v))
	}
	s := Spec{Use: str1(m, "use"), Short: str1(m, "short"), Long: str1(m, "long"), Example: str1(m, "example"),
		Args: str1(m, "args"), ArgsDesc: str1(m, "args_desc")}
	if s.Use == "" {
		return Spec{}, errors.New("a command needs a name")
	}
	var err error
	if s.Flags, err = flagsFrom(get(m, "flags")); err != nil {
		return Spec{}, fmt.Errorf("%s: %w", s.Use, err)
	}
	if s.Persistent, err = flagsFrom(get(m, "persistent")); err != nil {
		return Spec{}, fmt.Errorf("%s: %w", s.Use, err)
	}
	for _, sub := range list(get(m, "commands")) {
		c, err := specFrom(sub)
		if err != nil {
			return Spec{}, fmt.Errorf("%s: %w", s.Use, err)
		}
		s.Commands = append(s.Commands, c)
	}
	return s, nil
}

func flagsFrom(v object.Value) ([]Flag, error) {
	var out []Flag
	for _, item := range list(v) {
		m, ok := item.AsMap()
		if !ok {
			return nil, fmt.Errorf("a flag is a Hash, as Cobra::Flag#to_h makes it, not %s", stdlib.KindName(item))
		}
		enum, err := strs(get(m, "enum"))
		if err != nil {
			return nil, err
		}
		f := Flag{Type: str1(m, "type"), Name: str1(m, "name"), Desc: str1(m, "desc"), Default: str1(m, "default"), Enum: enum, Required: get(m, "required").Truthy()}
		if !slices.Contains([]string{"string", "strings", "bool", "text"}, f.Type) {
			return nil, fmt.Errorf("flag %q: type %q: give string, strings, bool or text", f.Name, f.Type)
		}
		out = append(out, f)
	}
	return out, nil
}

// get is m's value of the String key name, nil when it has none.
func get(m *object.Map, name string) object.Value {
	if v, ok := m.Get(text(name)); ok {
		return v
	}
	return object.Nil
}

func str1(m *object.Map, name string) string {
	s, _ := get(m, name).AsString()
	return s
}

// list is the elements of v, none when it is no list.
func list(v object.Value) []object.Value {
	if l, ok := v.AsList(); ok {
		return l.Elems
	}
	return nil
}

func strs(v object.Value) ([]string, error) {
	if v.IsNil() {
		return nil, nil
	}
	l, ok := v.AsList()
	if !ok {
		return nil, fmt.Errorf("a list of strings, not %s", stdlib.KindName(v))
	}
	out := make([]string, len(l.Elems))
	for i, item := range l.Elems {
		s, ok := item.AsString()
		if !ok {
			return nil, fmt.Errorf("a list of strings holds %s", stdlib.KindName(item))
		}
		out[i] = s
	}
	return out, nil
}
