package eval

import (
	"fmt"

	"github.com/cameo-lang/cameo/src/cameopb"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/str"
)

// Cameo::Reflect is what cameo says of a script's methods. Ruby asks
// instance_method(name) and UnboundMethod#parameters; cameo has no method
// objects, so on_method returns a MethodSpec, whose parameters, name and
// owner are named and shaped as Ruby's.
var (
	reflectModule   = object.NewModule("Reflect")
	methodSpecClass = object.NewClass("MethodSpec", object.ObjectClass)
)

// The fields of a MethodSpec, by their place.
const (
	specName = iota
	specOwner
	specParameters
	specDefaults
)

func installReflect() {
	reflectModule.Lexical = object.CameoModule
	object.CameoModule.Consts["Reflect"] = object.ClassValue(reflectModule)
	methodSpecClass.Lexical = reflectModule
	reflectModule.Consts["MethodSpec"] = object.ClassValue(methodSpecClass)

	reflectModule.DefineSingleton("on_method", 2, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return ctx.(*Interp).onMethod(args[0], args[1])
	})
	field := func(name string, i int) {
		methodSpecClass.Define(name, 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			return self.Instance().Fields[i], nil
		})
	}
	// The owner is a class, which the envelope does not carry: it goes by
	// its name and digest.
	methodSpecClass.Wire = &object.WireHook{Save: saveMethodSpec, Load: loadMethodSpec}
	field("name", specName)
	field("owner", specOwner)
	field("parameters", specParameters)
	field("defaults", specDefaults)
	// named is the names of the parameters of the kinds, in the order of
	// the parameter list.
	named := func(method string, kinds ...string) {
		methodSpecClass.Define(method, 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			var out []object.Value
			for _, p := range self.Instance().Fields[specParameters].List().Elems {
				pair := p.List().Elems
				kind, _ := pair[0].AsSymbol()
				for _, k := range kinds {
					if string(kind) == k {
						out = append(out, pair[1])
					}
				}
			}
			return object.NewList(out...), nil
		})
	}
	named("arg_names", "req", "opt", "rest")
	named("kw_names", "keyreq", "key")
	methodSpecClass.Define("inspect", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		f := self.Instance().Fields
		parameters, err := ctx.(*Interp).Inspect(f[specParameters])
		if err != nil {
			return object.Value{}, err
		}
		name, _ := f[specName].AsSymbol()
		owner, _ := f[specOwner].AsClass()
		return object.NewString(fmt.Sprintf("#<Cameo::Reflect::MethodSpec %s#%s %s>", owner.QualifiedName(), name, parameters), str.UTF8), nil
	})
	methodSpecClass.Define("to_s", 0, methodSpecClass.Methods["inspect"].Native)
}

// onMethod is Cameo::Reflect.on_method(klass, name): the MethodSpec of
// the method name that a value of klass answers.
func (in *Interp) onMethod(klass, name object.Value) (object.Value, error) {
	cls, ok := klass.AsClass()
	if !ok {
		return object.Value{}, in.raise(object.TypeError, 0, "on_method takes a class or a module, not %s", typeName(klass))
	}
	method, ok := name.AsSymbol()
	if !ok {
		if method, ok = name.AsString(); !ok {
			return object.Value{}, in.raise(object.TypeError, 0, "on_method takes a method's name as a Symbol or a String, not %s", typeName(name))
		}
	}
	m := cls.Lookup(method)
	if m == nil {
		return object.Value{}, in.raise(object.NameError, 0, "undefined method '%s' for class '%s'", method, cls.QualifiedName())
	}
	body, ok := m.Body.(*irProc)
	if !ok {
		return object.Value{}, in.raise(object.ArgumentError, 0, "%s#%s is not a method a script defined", cls.QualifiedName(), method)
	}
	ps := in.paramsOf(body)
	src := body.proc.GetParams()

	names := map[object.Sym]bool{}
	var parameters []object.Value
	add := func(kind, name string) {
		names[object.Intern(name)] = true
		parameters = append(parameters, object.NewList(object.Symbol(kind), object.Symbol(name)))
	}
	for _, p := range ps.Positional {
		switch {
		case p.Splat && p.Name == "":
			add("rest", "*")
		case p.Splat:
			add("rest", p.Name)
		case p.Default != nil:
			add("opt", p.Name)
		default:
			add("req", p.Name)
		}
	}
	for _, k := range ps.Keywords {
		if k.Default == nil {
			add("keyreq", k.Name)
		} else {
			add("key", k.Name)
		}
	}
	if ps.KwRest != "" {
		add("keyrest", ps.KwRest)
	}
	if ps.BlockParam != "" {
		add("block", ps.BlockParam)
	}

	// A default is evaluated as a call would, with no receiver and no
	// parameter bound: one that reads a parameter, or that fails without
	// a receiver, has no value of its own and is left out.
	defaults := object.NewMapBuilder()
	value := func(name string, seq *cameopb.Seq, deflt defaultFn) error {
		if deflt == nil {
			return nil
		}
		for _, read := range locals(body.unit, &cameopb.Proc{Code: seq.GetCode()}, nil) {
			if names[read] {
				return nil
			}
		}
		fr := &Frame{Self: object.Nil, Lexical: m.Lexical, File: m.File}
		v, err := deflt(in, newEnvOf(nil, ps.layout), fr)
		if err != nil {
			// The default needs what a call has: its receiver's methods
			// or state. It has no value without one.
			return nil
		}
		defaults.Set(object.Symbol(name), v)
		return nil
	}
	for i, p := range ps.Positional {
		if err := value(p.Name, src.GetPositional()[i].GetDefault(), p.Default); err != nil {
			return object.Value{}, err
		}
	}
	for i, k := range ps.Keywords {
		if err := value(k.Name, src.GetKeywords()[i].GetDefault(), k.Default); err != nil {
			return object.Value{}, err
		}
	}

	return object.InstanceValue(&object.Instance{Cls: methodSpecClass, Fields: []object.Value{
		specName:       object.Symbol(method),
		specOwner:      object.ClassValue(m.Owner),
		specParameters: object.NewList(parameters...),
		specDefaults:   object.MapValue(defaults.Map()),
	}}), nil
}

func saveMethodSpec(self object.Value) (object.Value, error) {
	f := self.Instance().Fields
	owner, _ := f[specOwner].AsClass()
	if owner.Name == "" {
		return object.Value{}, fmt.Errorf("a MethodSpec of a class no constant names cannot be serialised")
	}
	// A default the envelope cannot carry, such as a lambda, is left out,
	// so that a pause holding the MethodSpec does not fail for it.
	defaults := object.NewMapBuilder()
	if m, ok := f[specDefaults].AsMap(); ok {
		for _, k := range m.Keys() {
			if v, _ := m.Get(k); plainValue(v) {
				defaults.Set(k, v)
			}
		}
	}
	return object.NewList(f[specName], object.NewString(owner.QualifiedName(), str.UTF8),
		object.NewString(owner.Digest, str.UTF8), f[specParameters], object.MapValue(defaults.Map())), nil
}

// plainValue says v is a value the envelope carries whatever it holds:
// nil, a boolean, a number, a String, a Symbol, or an Array or a Hash of
// those.
func plainValue(v object.Value) bool {
	switch v.Kind() {
	case object.KindNil, object.KindBool, object.KindInt, object.KindBig, object.KindFloat,
		object.KindString, object.KindASCII, object.KindBytes, object.KindSymbol:
		return true
	case object.KindList:
		l, _ := v.AsList()
		for _, e := range l.Elems {
			if !plainValue(e) {
				return false
			}
		}
		return true
	case object.KindMap:
		m, _ := v.AsMap()
		if dflt, proc := m.Default(); !dflt.IsZero() || !proc.IsZero() {
			return false
		}
		for _, k := range m.Keys() {
			if e, _ := m.Get(k); !plainValue(k) || !plainValue(e) {
				return false
			}
		}
		return true
	}
	return false
}

// loadMethodSpec reads what saveMethodSpec saved. A Symbol is a String in
// what Marshal.load reads, so the names are made Symbols again.
func loadMethodSpec(state object.Value, classNamed func(name, digest string) *object.Class) (object.Value, error) {
	broken := fmt.Errorf("not what a MethodSpec saves")
	l, ok := state.AsList()
	if !ok || len(l.Elems) != 5 {
		return object.Value{}, broken
	}
	name, _ := l.Elems[1].AsString()
	digest, _ := l.Elems[2].AsString()
	owner := classNamed(name, digest)
	isName := func(v object.Value) bool {
		return v.Kind() == object.KindString || v.Kind() == object.KindASCII || v.Kind() == object.KindSymbol
	}
	parameters, isList := l.Elems[3].AsList()
	defaults, isMap := l.Elems[4].AsMap()
	if owner == nil || !isList || !isMap || !isName(l.Elems[0]) {
		return object.Value{}, broken
	}
	symbol := func(v object.Value) object.Value {
		if s, ok := v.AsString(); ok {
			return object.Symbol(s)
		}
		return v
	}
	pairs := make([]object.Value, len(parameters.Elems))
	for i, p := range parameters.Elems {
		pair, ok := p.AsList()
		if !ok || len(pair.Elems) != 2 || !isName(pair.Elems[0]) || !isName(pair.Elems[1]) {
			return object.Value{}, broken
		}
		pairs[i] = object.NewList(symbol(pair.Elems[0]), symbol(pair.Elems[1]))
	}
	byName := object.NewMapBuilder()
	for i, k := range defaults.Keys() {
		if !isName(k) {
			return object.Value{}, broken
		}
		byName.Set(symbol(k), defaults.Values()[i])
	}
	return object.InstanceValue(&object.Instance{Cls: methodSpecClass, Fields: []object.Value{
		specName:       symbol(l.Elems[0]),
		specOwner:      object.ClassValue(owner),
		specParameters: object.NewList(pairs...),
		specDefaults:   object.MapValue(byName.Map()),
	}}), nil
}
