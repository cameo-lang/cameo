package eval

import (
	"sort"
	"strings"

	"github.com/cameo-lang/cameo/src/lib/erb"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/stdlib"
	"github.com/cameo-lang/cameo/src/str"
	"github.com/cameo-lang/cameo/src/syntax"
)

// template is an ERB's state: the template and the code it compiles to.
type template struct {
	source, code string
}

// installERB defines ERB.new, ERB#src, ERB#result and
// ERB#result_with_hash, which run a template's code (lib/erb compiles
// it). A template runs at the top level, with no variable but the locals
// result_with_hash binds: the caller takes its values apart and names
// them, and the template cannot reach the caller's variables.
func installERB() {
	c := erb.ERBClass
	c.DefineSingleton("new", -1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(args) == 0 {
			return object.Value{}, stdlib.ArgError(ctx, 0, "1")
		}
		source, err := stdlib.WantString(ctx, args[0])
		if err != nil {
			return object.Value{}, err
		}
		code, err := erb.Compile(source)
		if err != nil {
			return object.Value{}, ctx.Raise(object.ArgumentError, "%s", err.Error())
		}
		return object.InstanceValue(&object.Instance{Cls: self.Cls(), Message: &template{source: source, code: code}}), nil
	})
	of := func(v object.Value) *template { return v.Instance().Message.(*template) }
	c.Define("src", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.NewString(of(self).code, str.UTF8), nil
	})
	c.Define("result", -1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return ctx.(*Interp).renderERB(of(self), nil)
	})
	c.Define("result_with_hash", -1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		// result_with_hash(title: t) passes its Hash as keywords.
		if len(args) == 0 && kw != nil {
			args = []object.Value{object.MapValue(kw)}
		}
		if len(args) != 1 {
			return object.Value{}, stdlib.ArgError(ctx, len(args), "1")
		}
		if args[0].Kind() != object.KindMap {
			return object.Value{}, ctx.Raise(object.TypeError, "no implicit conversion of %s into Hash", stdlib.KindName(args[0]))
		}
		m := args[0].Map()
		locals := map[string]object.Value{}
		for i, k := range m.Keys() {
			name, err := stdlib.WantString(ctx, k)
			if err != nil {
				return object.Value{}, err
			}
			locals[name] = m.Values()[i]
		}
		return ctx.(*Interp).renderERB(of(self), locals)
	})
}

// renderERB runs t's code with locals bound, and returns what it writes,
// an HTML::SafeString.
func (in *Interp) renderERB(t *template, locals map[string]object.Value) (object.Value, error) {
	names := make([]string, 0, len(locals))
	for name := range locals {
		names = append(names, name)
	}
	sort.Strings(names)
	var prelude strings.Builder
	env := NewEnv(nil)
	for _, name := range names {
		if !erb.LocalName(name) {
			return object.Value{}, in.raise(object.ArgumentError, 0, "%q is not the name of a local variable", name)
		}
		prelude.WriteString(name + " = nil if false; ")
		env.bind(name, locals[name])
	}
	prog, err := syntax.Parse("(erb)", prelude.String()+t.code)
	if err != nil {
		return object.Value{}, in.raise(object.ArgumentError, 0, "%s", err.Error())
	}
	return in.runProgram("(erb)", prog, env, in.topFrame())
}

// BindTop binds the variable name at the top level of the run to v, for a
// host that gives a template its locals (cameo.LoadTemplateFromString).
func (in *Interp) BindTop(name string, v object.Value) { in.top.bind(name, v) }
