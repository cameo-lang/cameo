package eval

import (
	"github.com/cameo-lang/cameo/src/codes"
	"github.com/cameo-lang/cameo/src/lib"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/stdlib"
	"github.com/cameo-lang/cameo/src/str"
	"github.com/cameo-lang/cameo/src/syntax"
	"path/filepath"
	"strings"
)

// installStdlib installs the standard library once per process: the Go
// methods of the builtin classes, the libraries under src/lib, and the
// Proc methods, which know this package's Proc.
func installStdlib() {
	stdlib.Install()
	lib.Install()
	installERB()
	installReflect()
	// Last: it wraps every String method defined before it, the
	// libraries' as well as the core's.
	stdlib.InstallStringEncodings()
	// Everything the binary bound at the top level, the core and the
	// libraries, is Cameo::Native::Name as well.
	object.MirrorNative()
	installRaise()
	installCameo()
	newException := func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return ctx.(*Interp).newException(self.Cls(), args, kw, block)
	}
	object.ExceptionClass.DefineSingleton("new", -1, newException)
	object.ExceptionClass.DefineSingleton("exception", -1, newException)
	procClass := object.ProcClass
	call := func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return ctx.(*Interp).callBlock(self, args, kw, block)
	}
	procClass.Define("call", -1, call)
	procClass.Define("()", -1, call)
	procClass.Define("[]", -1, call)
	procClass.Define("yield", -1, call)
	procClass.Define("===", -1, call)
	// to_s is binary, as Ruby's is.
	procClass.Define("to_s", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.Bytes([]byte(ctx.(*Interp).procInspect(proc(self)))), nil
	})
	procClass.Define("inspect", 0, procClass.Methods["to_s"].Native)
	procClass.Define("to_proc", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return self, nil
	})
	procClass.Define("lambda?", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.Bool(proc(self).Strict), nil
	})
	procClass.Define("arity", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.Int(ctx.(*Interp).arity(proc(self))), nil
	})
	// A symbol's proc calls the method of that name on its first argument,
	// as &:name does.
	object.SymbolClass.Define("to_proc", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return procValue(&Proc{Sym: self.Str()}), nil
	})
	// A hash's proc is a lambda that looks a key up, as Ruby's
	// Hash#to_proc is.
	object.MapClass.Define("to_proc", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return hashProc(self), nil
	})
	procClass.Define("curry", -1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.Value{}, ctx.Raise(object.NotImplementedErr, "curry is not supported")
	})
}

func init() {
	object.ObjectClass.Define("with", -1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return ctx.(*Interp).withChanges(self, args, kw, block)
	})
	// tap is Ruby's: it yields the receiver and returns it unchanged.
	object.ObjectClass.Define("tap", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if block.IsZero() {
			return object.Value{}, ctx.Raise(object.LocalJumpError, "no block given (yield)")
		}
		if _, err := ctx.Yield(block, self); err != nil {
			return object.Value{}, err
		}
		return self, nil
	})
	// Class#new builds an instance of a user class and runs its initialize.
	object.ClassClass.Define("new", -1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return ctx.(*Interp).newInstance(self.Cls(), args, kw, block)
	})
	// debugger and binding.break stop the run when the debugger is on
	// (debug.go); without the debug library they are undefined, as in
	// Ruby.
	breakHere := func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		in := ctx.(*Interp)
		if in.loaded == nil || !in.loaded["debug"] {
			return object.Value{}, in.raise(object.NoMethodError, 0, "undefined method 'debugger': require \"debug\" first")
		}
		in.Break()
		return object.Nil, nil
	}
	object.DefineFunction("debugger", 0, breakHere)
	binding := object.NewClass("Binding", object.ObjectClass)
	object.ObjectClass.Consts["Binding"] = object.ClassValue(binding)
	binding.Define("break", -1, breakHere)
	binding.Define("b", -1, breakHere)
	binding.Define("irb", 0, breakHere)
	object.DefineFunction("binding", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.InstanceValue(&object.Instance{Cls: binding}), nil
	})
	object.DefineFunction("require", 1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return ctx.(*Interp).require(args[0])
	})
	// send calls the method its first argument names, as a call written
	// with that name would, method_missing and top-level methods included.
	// It never rebinds its receiver, so it refuses what a direct call on a
	// receiver cameo cannot rebind refuses, and initialize, which only new
	// runs.
	send := func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(args) == 0 {
			return object.Value{}, ctx.Raise(object.ArgumentError, "no method name given")
		}
		name, ok := args[0].AsSymbol()
		if !ok {
			if name, ok = args[0].AsString(); !ok {
				shown, err := ctx.(*Interp).Inspect(args[0])
				if err != nil {
					return object.Value{}, err
				}
				return object.Value{}, ctx.Raise(object.TypeError, "%s is not a symbol nor a string", shown)
			}
		}
		if name == "initialize" {
			return object.Value{}, ctx.Raise(object.CameoError, "%s", codes.Link("send(:initialize): initialize runs only in new", "meta"))
		}
		// A bang method a class defines is a call like any other, and so
		// is the []= of a class that defines one, which copies, as
		// assignment reaches it.
		defined := strings.HasSuffix(name, "!") && self.Class().Lookup(name) != nil ||
			name == "[]=" && userMethod(self, "[]=") != nil
		if msg, refused := syntax.Refused(name); (refused || name == "[]=") && !defined {
			code := syntax.RefusedCode(name)
			if !refused {
				msg, code = "[]= is not supported; use assignment, which copies", "mut"
			}
			return object.Value{}, ctx.Raise(object.CameoError, "send(:%s): %s", name, codes.Link(msg, code))
		}
		if v, handled, err := ctx.(*Interp).mutating(nil, self, "x", name, args[1:], kw, block, false, 0); handled {
			return v, err
		}
		return ctx.(*Interp).call(nil, self, name, args[1:], kw, block, true, 0)
	}
	object.BasicObjectClass.Define("__send__", -1, send)
	object.ObjectClass.Define("send", -1, send)
	// public_send is send refusing what a call with a receiver refuses: a
	// function of Kernel.
	object.ObjectClass.Define("public_send", -1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(args) > 0 {
			name, ok := args[0].AsSymbol()
			if !ok {
				name, _ = args[0].AsString()
			}
			if m := ctx.(*Interp).findMethod(self, name); m != nil && m.Private {
				return object.Value{}, ctx.(*Interp).privateMethod(self, name, 0)
			}
		}
		return send(ctx, self, args, kw, block)
	})
	// method_missing is what super reaches from a class's own: the
	// NoMethodError for the name.
	object.BasicObjectClass.Define("method_missing", -1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		in := ctx.(*Interp)
		if len(args) == 0 {
			return object.Value{}, in.raise(object.ArgumentError, 0, "no method name given")
		}
		name, _ := args[0].AsSymbol()
		return object.Value{}, in.noMethod(self, name, args[1:], false, 0)
	})
	object.DefineFunction("catch", -1, catchBlock)
	object.DefineFunction("throw", -1, throwTag)
	// __FILE__ is the script's path as it was given, and __dir__ the
	// absolute directory it is in.
	object.DefineFunction("__FILE__", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.NewString(ctx.(*Interp).file, str.UTF8), nil
	})
	object.DefineFunction("__dir__", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		abs, err := filepath.Abs(ctx.(*Interp).file)
		if err != nil {
			return object.Nil, nil
		}
		return object.NewString(filepath.Dir(abs), str.UTF8), nil
	})
	object.ClassClass.Define("allocate", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.Value{}, ctx.Raise(object.NoMethodError, "%s", codes.Link("allocate is not supported: use new", "meta"))
	})
}

// newInstance is Class#new: an instance with its fields at their defaults,
// filled by initialize. Without initialize the fields come as keywords.
func (in *Interp) newInstance(cls *object.Class, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
	if cls == object.ClassClass {
		return in.newClass(args, block)
	}
	if cls.IsModule {
		return object.Value{}, in.raise(object.NoMethodError, 0, "undefined method 'new' for module %s", cls.QualifiedName())
	}
	if cls.Digest == "" && cls != object.ObjectClass {
		return object.Value{}, in.raise(object.NoMethodError, 0, "%s", codes.Link("undefined method 'new' for class "+cls.QualifiedName()+": use a literal", "lit"))
	}
	inst := allocate(cls)
	if m := cls.Lookup("initialize"); m != nil && m.Body != nil {
		if _, err := in.invoke(m, object.InstanceValue(inst), args, kw, block, 0); err != nil {
			return object.Value{}, err
		}
		return object.InstanceValue(inst), nil
	}
	// One positional map stands for the keywords: what a Go host passes.
	if len(args) == 1 && kw == nil {
		if m, ok := args[0].AsMap(); ok {
			kw, args = m, nil
		}
	}
	if len(args) > 0 {
		return object.Value{}, in.raise(object.ArgumentError, 0, "wrong number of arguments (given %d, expected 0): %s takes its fields as keywords", len(args), cls.QualifiedName())
	}
	if kw != nil {
		for i, k := range kw.Keys() {
			name, ok := k.AsFieldName()
			if !ok {
				return object.Value{}, in.raise(object.ArgumentError, 0, "%s.new: fields are named by symbols", cls.QualifiedName())
			}
			idx, ok := cls.FieldIndex[name]
			if !ok {
				return object.Value{}, in.raise(object.ArgumentError, 0, "%s.new: unknown field %s", cls.QualifiedName(), name)
			}
			v, err := in.checkField(cls.Fields[idx], kw.Values()[i], 0)
			if err != nil {
				return object.Value{}, err
			}
			inst.Fields[idx] = v
		}
	}
	return object.InstanceValue(inst), nil
}

// allocate makes an instance of cls with every field at its default.
func allocate(cls *object.Class) *object.Instance {
	inst := &object.Instance{Cls: cls, Fields: make([]object.Value, len(cls.Fields))}
	for i, f := range cls.Fields {
		inst.Fields[i] = f.Default
		if f.Default.IsZero() {
			inst.Fields[i] = object.Empty(f.Type)
		}
	}
	return inst
}

// initializer returns the initialize a script defined for cls, when new
// on cls is Class#new making an instance and running that method: the
// case the evaluator runs as an activation. meth is the method the call
// of new found.
func (in *Interp) initializer(meth *object.Method, recv object.Value) *object.Method {
	if meth == nil || meth.Owner != object.ClassClass || meth.Name != "new" || meth.Body != nil {
		return nil
	}
	cls, ok := recv.AsClass()
	if !ok || cls == object.ClassClass || cls.IsModule || (cls.Digest == "" && cls != object.ObjectClass) {
		return nil
	}
	if init := cls.Lookup("initialize"); in.runs(init, true) {
		return init
	}
	return nil
}

// hashProc is the proc of a hash: a lambda that returns hash[key].
func hashProc(h object.Value) object.Value {
	return procValue(&Proc{Sym: "[]", Recv: h, Strict: true})
}

// ownLibraries are the names require accepts that no package under
// src/lib installs: the evaluator's own.
var ownLibraries = map[string][]string{
	// debug switches the debugger on; see debug.go.
	"debug": nil,
	// cameo/runner is the Ruby library that gives CRuby Cameo::Runner;
	// cameo has Cameo::Runner built in.
	"cameo/runner": nil,
}

// libraryAlso returns the libraries require loads along with name, and
// whether name is a library at all: one lib.Libraries registers, or one
// of the evaluator's own.
func libraryAlso(name string) ([]string, bool) {
	if also, ok := lib.Libraries[name]; ok {
		return also, true
	}
	also, ok := ownLibraries[name]
	return also, ok
}

// libraryFile returns the file name require compiles the library name
// written in cameo as, which its unit carries.
func libraryFile(name string) string { return name + ".cameo" }

// require loads a library cameo builds in, true the first time and false
// after, as Ruby's does; any other name is a LoadError, since a script is
// one file.
func (in *Interp) require(name object.Value) (object.Value, error) {
	s, ok := name.AsString()
	if !ok {
		return object.Value{}, in.raise(object.TypeError, 0, "no implicit conversion of %s into String", typeName(name))
	}
	also, builtin := libraryAlso(s)
	source, written := lib.Sources[s]
	if !builtin && !written {
		return object.Value{}, in.raise(object.LoadError, 0, "%s", codes.Link("cannot load such file -- "+s, "req"))
	}
	// A library that does I/O loads only where the program allows it, by
	// its kind or by its name: net/http needs AllowIO("network") or
	// AllowIO("net/http").
	allowed := s
	if name := lib.IONames[s]; name != "" {
		allowed = name
	}
	if kind := lib.IOKinds[s]; kind != "" && !in.IOAllowed(allowed) {
		return object.Value{}, in.raise(object.LoadError, 0, "cannot load such file -- %s: the host allows no %s I/O; run the script with cameo --io=%s, or let the program say AllowIO(%q) or AllowIO(%q)", s, kind, kind, kind, allowed)
	}
	if in.loaded[s] {
		return object.False, nil
	}
	if in.loaded == nil {
		in.loaded = map[string]bool{}
	}
	// The name is marked loaded before a source runs, so that a library
	// which requires itself, or two that require each other, get false
	// from the inner require; a source that fails leaves the name
	// unmarked, and the next require of it raises again.
	in.loaded[s] = true
	for _, lib := range also {
		in.loaded[lib] = true
	}
	// A library that is there only once required defines its constants
	// in this program now. An async call shares its program's constants
	// with the other calls, and cannot add to them: a library its program
	// has not required is refused there.
	defined := map[string]object.Value{}
	for _, name := range append([]string{s}, also...) {
		if defines := lib.Defines[name]; defines != nil {
			for k, v := range defines() {
				if _, ok := in.consts[k]; !ok {
					defined[k] = v
				}
			}
		}
	}
	if len(defined) > 0 {
		if in.isWorker {
			delete(in.loaded, s)
			for _, l := range also {
				delete(in.loaded, l)
			}
			return object.Value{}, in.raise(object.LoadError, 0, "cannot load %s from an async call: require it at the top level", s)
		}
		for k, v := range defined {
			in.consts[k] = v
		}
		in.changedTop()
	}
	if written {
		// A library written in cameo runs at the top level of the script,
		// once, so that its classes are the script's: a worker's top level
		// is a snapshot every worker shares, so a worker cannot load one.
		if in.isWorker {
			delete(in.loaded, s)
			return object.Value{}, in.raise(object.LoadError, 0, "cannot load %s from an async call: a library written in cameo is required at the top level", s)
		}
		file := libraryFile(s)
		prog, err := syntax.Parse(file, source)
		if err != nil {
			delete(in.loaded, s)
			return object.Value{}, in.raise(object.SyntaxError, 0, "%v", err)
		}
		fr := in.topFrame()
		fr.File = file
		if _, err := in.runProgram(file, prog, in.top, fr); err != nil {
			delete(in.loaded, s)
			// The library's error, with the library's file and line,
			// which the script's own report would misname.
			if exc, ok := err.(*object.Exception); ok {
				return object.Value{}, in.raise(object.LoadError, 0, "cannot load %s: %s:%d: %s (%s)", s, file, exc.Line, exc.Message, exc.Cls.QualifiedName())
			}
			return object.Value{}, err
		}
	}
	in.bringToTop(s)
	for _, lib := range also {
		in.bringToTop(lib)
	}
	if s == "debug" && in.console != nil {
		in.Debug(in.console, in.consoleOut, in.source, false)
	}
	return object.True, nil
}

// catchTag is a running catch block's tag.
type catchTag struct{ tag object.Value }

// catchBlock is Kernel#catch: it calls the block with the tag, a new
// Object when none is given, and returns the block's value, or the value
// a throw of the tag passes.
func catchBlock(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
	in := ctx.(*Interp)
	if len(args) > 1 {
		return object.Value{}, in.raise(object.ArgumentError, 0, "wrong number of arguments (given %d, expected 0..1)", len(args))
	}
	if block.IsZero() {
		return object.Value{}, in.raise(object.LocalJumpError, 0, "no block given (yield)")
	}
	tag := object.InstanceValue(&object.Instance{Cls: object.ObjectClass})
	if len(args) == 1 {
		tag = args[0]
	}
	c := &catchTag{tag: tag}
	in.catches = append(in.catches, c)
	v, err := in.callBlock(block, []object.Value{tag}, nil, object.Value{})
	in.catches = in.catches[:len(in.catches)-1]
	if ctl, ok := err.(*control); ok && ctl.kind == ctrlThrow && ctl.target == c {
		return ctl.value, nil
	}
	return v, err
}

// throwTag is Kernel#throw: it ends the innermost catch of the tag with
// the value, running the ensure clauses on the way and no rescue, or
// raises UncaughtThrowError when no catch of the tag is running. A tag is
// a catch's when the two are equal, except that an instance is only its
// own tag: the Object a catch makes up is equal to every other.
func throwTag(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
	in := ctx.(*Interp)
	if len(args) < 1 || len(args) > 2 {
		return object.Value{}, in.raise(object.ArgumentError, 0, "wrong number of arguments (given %d, expected 1..2)", len(args))
	}
	tag, value := args[0], object.Nil
	if len(args) == 2 {
		value = args[1]
	}
	for i := len(in.catches) - 1; i >= 0; i-- {
		c := in.catches[i]
		same := object.Same(c.tag, tag)
		if !same && c.tag.Kind() != object.KindInstance && tag.Kind() != object.KindInstance {
			eq, err := in.Equal(c.tag, tag)
			if err != nil {
				return object.Value{}, err
			}
			same = eq
		}
		if same {
			return object.Value{}, &control{kind: ctrlThrow, value: value, target: c}
		}
	}
	shown, err := in.Inspect(tag)
	if err != nil {
		return object.Value{}, err
	}
	return object.Value{}, &object.Exception{Cls: object.UncaughtThrowError, Message: "uncaught throw " + shown,
		Attrs: map[string]object.Value{"tag": tag, "value": value}}
}

// bringToTop includes at the top level the modules the library name brings
// there (lib.TopLevel), once: what the script calls without a receiver.
func (in *Interp) bringToTop(name string) {
	changed := false
	for _, m := range lib.TopLevel[name] {
		if !in.mainClass.IsA(m) {
			in.mainClass.Include(m)
			changed = true
		}
	}
	if changed {
		in.changedTop()
	}
}
