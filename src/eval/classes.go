package eval

import (
	"fmt"
	"github.com/cameo-lang/cameo/src/lib"
	"strings"

	"github.com/cameo-lang/cameo/src/codes"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/syntax"
)

// readField reads a field of self, as `self.name` does.
func (in *Interp) readField(name string, fr *Frame, line int) (object.Value, error) {
	inst, ok := fr.Self.AsInstance()
	if !ok {
		return object.Value{}, in.raise(object.NameError, line, "self.%s: %s has no fields", name, typeName(fr.Self))
	}
	v, ok := inst.Field(name)
	if !ok {
		return object.Value{}, in.raise(object.NameError, line, "self.%s: %s has no field %s", name, inst.Cls.QualifiedName(), name)
	}
	if v.IsZero() {
		return object.Nil, nil
	}
	return v, nil
}

// writeField sets a field of the instance initialize is building, or an
// attribute of the class whose body is running, as `self.name = v` does.
func (in *Interp) writeField(name string, v object.Value, fr *Frame, line int) error {
	var cls *object.Class
	var fields []object.Value
	switch {
	case fr.Self.Kind() == object.KindClass:
		return in.writeAttr(name, v, fr, line)
	case fr.Building != nil:
		cls, fields = fr.Building.Cls, fr.Building.Fields
	case fr.BuildingExc != nil:
		cls, fields = fr.BuildingExc.Cls, fr.BuildingExc.Fields
	default:
		return in.raise(object.CameoError, line, "self.%s = …: a field is set in initialize, and a class attribute while the class body runs", name)
	}
	idx, ok := cls.FieldIndex[name]
	if !ok {
		return in.raise(object.NameError, line, "self.%s = …: %s has no field %s", name, cls.QualifiedName(), name)
	}
	checked, err := in.checkField(cls.Fields[idx], v, line)
	if err != nil {
		return err
	}
	fields[idx] = checked
	return nil
}

// writeAttr sets an attribute of the class self is, while its body runs:
// from the body itself, or from a class method the body calls. A class is
// sealed when its body ends, as an instance is when initialize returns.
func (in *Interp) writeAttr(name string, v object.Value, fr *Frame, line int) error {
	cls, _ := fr.Self.AsClass()
	if _, ok := cls.Attrs[name]; !ok {
		return in.raise(object.NameError, line, "self.%s = …: %s has no attribute %s", name, cls.QualifiedName(), name)
	}
	if !cls.Open {
		return in.raise(object.CameoError, line, "self.%s = …: %s is sealed: an attribute is set while the class body runs", name, cls.QualifiedName())
	}
	cls.Attrs[name] = v
	return nil
}

// lookupConst finds a constant: in the lexical scopes innermost first, then
// along the innermost class's ancestors, then at the top level.
func (in *Interp) lookupConst(name string, fr *Frame, line int) (object.Value, error) {
	for i := len(fr.Lexical) - 1; i >= 0; i-- {
		if v, ok := fr.Lexical[i].Consts[name]; ok {
			return v, nil
		}
	}
	if len(fr.Lexical) > 0 {
		for _, a := range fr.Lexical[len(fr.Lexical)-1].Ancestors() {
			// Object's constants are the program's top level, whose own,
			// in.consts, come first: a module a library opened is the
			// program's copy there (libraryOpens).
			if a == object.ObjectClass {
				if v, ok := in.consts[name]; ok {
					return v, nil
				}
			}
			if v, ok := a.Consts[name]; ok {
				return v, nil
			}
		}
	}
	if v, ok := in.consts[name]; ok {
		return v, nil
	}
	if v, ok := object.ObjectClass.Consts[name]; ok {
		return v, nil
	}
	return object.Value{}, uninitialized(object.ObjectClass, name, name, line)
}

// uninitialized makes the NameError for a constant scope lacks, which
// the message names as shown.
func uninitialized(scope *object.Class, name, shown string, line int) error {
	// A constant of a library that is there only once required says so.
	for library, defines := range lib.Defines {
		if _, ok := defines()[name]; ok && scope == object.ObjectClass {
			shown += fmt.Sprintf(": require %q first", library)
		}
	}
	return &object.Exception{Cls: object.NameError, Line: line, Message: codes.Link("uninitialized constant "+shown, constantCode(shown)),
		Attrs: map[string]object.Value{"name": object.Symbol(name), "receiver": object.ClassValue(scope)}}
}

// topConst is `::Name`: the top-level constant name.
func (in *Interp) topConst(name string, line int) (object.Value, error) {
	if v, ok := in.consts[name]; ok {
		return v, nil
	}
	if v, ok := object.ObjectClass.Consts[name]; ok {
		return v, nil
	}
	return object.Value{}, uninitialized(object.ObjectClass, name, name, line)
}

// scopedConst is `Scope::Name`: the constant name of the class or module
// v, or of one of its ancestors.
func (in *Interp) scopedConst(v object.Value, name string, line int) (object.Value, error) {
	scope, ok := v.AsClass()
	if !ok {
		return object.Value{}, in.raise(object.TypeError, line, "%s is not a class/module", typeName(v))
	}
	for _, a := range scope.Ancestors() {
		if v, ok := a.Consts[name]; ok {
			return v, nil
		}
	}
	return object.Value{}, uninitialized(scope, name, scope.QualifiedName()+"::"+name, line)
}

// defineConst binds a constant in the innermost lexical scope. A constant
// is a value bound to a name: binding it again replaces the binding.
func (in *Interp) defineConst(name string, v object.Value, fr *Frame, line int) error {
	if _, builtin := object.ObjectClass.Consts[name]; builtin && len(fr.Lexical) == 0 {
		return in.raise(object.CameoError, line, "cannot reassign the builtin constant %s", name)
	}
	// A class from Class.new takes the name of the first constant it is
	// bound to, as in Ruby.
	if cls, ok := v.AsClass(); ok && cls.Name == "" {
		cls.Name = name
		if len(fr.Lexical) > 0 {
			cls.Lexical = fr.Lexical[len(fr.Lexical)-1]
		}
	}
	in.bindConst(fr, name, v)
	return nil
}

// newClass is Class.new(superclass = Object) { body }: a class built at
// run time, its block run as the class body with the class as self and as
// the target of def, closing over the block's locals. It is identified by
// its block's digest, and named by the first constant it is bound to.
func (in *Interp) newClass(args []object.Value, block object.Value) (object.Value, error) {
	if len(args) > 1 {
		return object.Value{}, in.raise(object.ArgumentError, 0, "wrong number of arguments (given %d, expected 0..1)", len(args))
	}
	super := object.ObjectClass
	if len(args) == 1 {
		s, ok := args[0].AsClass()
		if !ok || s.IsModule {
			return object.Value{}, in.raise(object.TypeError, 0, "superclass must be a Class (%s given)", typeName(args[0]))
		}
		super = s
	}
	if msg, refused := subclassRefused(super); refused {
		return object.Value{}, in.raise(object.CameoError, 0, "Class.new(%s): %s", super.Name, codes.Link(msg, "bobj"))
	}
	cls := object.NewClass("", super)
	cls.Digest = "new:" + super.QualifiedName()
	if err := in.inheritFields(cls, super); err != nil {
		return object.Value{}, err
	}
	if block.IsZero() {
		return object.ClassValue(cls), nil
	}
	p, ok := asProc(block)
	if !ok || !p.written() {
		return object.Value{}, in.raise(object.TypeError, 0, "Class.new takes a literal block")
	}
	cls.Digest = "new:" + p.IR.proc.GetDigest()
	env := NewEnv(p.Env)
	if ps := in.code.irParams(p.IR); len(ps.Positional) > 0 {
		env.Define(ps.Positional[0].Name, object.ClassValue(cls))
	}
	lexical := append(append([]*object.Class{}, p.Frame.Lexical...), cls)
	bodyFrame := &Frame{Self: object.ClassValue(cls), Lexical: lexical, DefTarget: cls, File: p.Frame.File}
	cls.Open = true
	_, err := in.runBody(p.IR, env, bodyFrame)
	cls.Open = false
	if err != nil {
		return object.Value{}, err
	}
	return object.ClassValue(cls), nil
}

// constTable is where a definition in fr binds its name: the innermost
// lexical class's constants, or the interpreter's top-level ones.
func (in *Interp) constTable(fr *Frame) map[string]object.Value {
	if len(fr.Lexical) > 0 {
		return fr.Lexical[len(fr.Lexical)-1].Consts
	}
	return in.consts
}

// bindConst binds name to v where a definition in fr binds its name.
func (in *Interp) bindConst(fr *Frame, name string, v object.Value) {
	in.constTable(fr)[name] = v
	if len(fr.Lexical) == 0 {
		in.changedTop()
	}
}

// defineMethod defines the method name on the class a def in fr defines
// on, or with singleton set as a class method of it. body is the proc of
// the method's body, which a user method's Body holds.
func (in *Interp) defineMethod(name string, singleton bool, body *irProc, fr *Frame, line int) (object.Value, error) {
	target := fr.DefTarget
	if target == nil {
		target = in.mainClass
	}
	table := target.Methods
	if singleton {
		table = target.SingletonMethods
	}
	// A second def of a name replaces the first, as in Ruby. The same
	// definition evaluated again, as a loop around it does, changes nothing,
	// and leaves the method caches as they are.
	if existing, ok := table[name]; ok && existing.Owner == target && existing.Body != nil {
		if before, ok := existing.Body.(*irProc); ok && before.proc == body.proc {
			return object.Symbol(name), nil
		}
	}
	if existing, ok := table[name]; ok && existing.Native != nil && existing.Body == nil && existing.Owner == target {
		if _, isField := target.FieldIndex[name]; isField {
			return object.Value{}, in.raise(object.CameoError, line, "def %s: %s is a field of %s, and fields read themselves", name, name, target.QualifiedName())
		}
		if _, isAttr := target.AttrDefaults[name]; isAttr && singleton {
			return object.Value{}, in.raise(object.CameoError, line, "def self.%s: %s is an attribute of %s, and attributes read themselves", name, name, target.QualifiedName())
		}
		return object.Value{}, in.raise(object.CameoError, line, "cannot replace the builtin method %s of %s", name, target.Name)
	}
	m := &object.Method{Name: name, Owner: target, Body: body, Arity: -1, Lexical: fr.Lexical, File: fr.File}
	if singleton {
		target.SetSingletonMethod(m)
	} else {
		target.SetMethod(m)
	}
	if target == in.mainClass {
		in.changedTop()
	}
	return object.Symbol(name), nil
}

// classDecl is what a class or module statement declares: the name, the
// digest of the definition, and its line.
type classDecl struct {
	Name, Digest string
	line         int
}

func (d classDecl) Line() int { return d.line }

// bodyFn runs the body of a class or module in the scope and frame made
// for it.
type bodyFn func(env *Env, fr *Frame) (object.Value, error)

// defineClass is evalClassDef once the superclass is evaluated: v, when
// hasSuper says the statement names one.
func (in *Interp) defineClass(n classDecl, v object.Value, hasSuper bool, body bodyFn, fr *Frame) (object.Value, error) {
	table := in.constTable(fr)
	var super *object.Class
	if hasSuper {
		cls, ok := v.AsClass()
		if !ok || cls.IsModule {
			return object.Value{}, in.raise(object.TypeError, n.Line(), "superclass must be a Class (%s given)", typeName(v))
		}
		super = cls
	}
	if msg, refused := subclassRefused(super); refused {
		return object.Value{}, in.raise(object.CameoError, n.Line(), "class %s < %s: %s", n.Name, super.Name, codes.Link(msg, "bobj"))
	}
	previous, bound := table[n.Name]
	existing, _ := previous.AsClass()
	if existing != nil && !existing.IsModule && ranLast(existing, n.Digest) && (super == nil || existing.Super == super) {
		return object.ClassValue(existing), nil
	}
	if _, builtin := object.ObjectClass.Consts[n.Name]; builtin && len(fr.Lexical) == 0 {
		return object.Value{}, in.raise(object.CameoError, n.Line(), "cannot redefine the builtin class %s", n.Name)
	}
	if hostDefined(previous) {
		return object.Value{}, in.raise(object.CameoError, n.Line(), "cannot redefine the module %s, which the host defines", n.Name)
	}
	var cls *object.Class
	switch {
	case existing != nil && existing.IsModule:
		return object.Value{}, in.raise(object.TypeError, n.Line(), "%s is not a class", n.Name)
	case existing != nil:
		if super != nil && super != existing.Super {
			return object.Value{}, in.raise(object.TypeError, n.Line(), "superclass mismatch for class %s", n.Name)
		}
		cls = existing.Copy()
		cls.Digest = existing.Digest + "+" + n.Digest
	default:
		if super == nil {
			super = object.ObjectClass
		}
		cls = object.NewClass(n.Name, super)
		cls.Digest = n.Digest
		if len(fr.Lexical) > 0 {
			cls.Lexical = fr.Lexical[len(fr.Lexical)-1]
		}
		if err := in.inheritFields(cls, super); err != nil {
			return object.Value{}, withLine(err, n.Line())
		}
	}
	if err := in.evalBound(cls, existing, body, fr, previous, bound); err != nil {
		return object.Value{}, err
	}
	return object.ClassValue(cls), nil
}

// defineModule binds the module n declares to its name and runs its body.
func (in *Interp) defineModule(n classDecl, body bodyFn, fr *Frame) (object.Value, error) {
	table := in.constTable(fr)
	previous, bound := table[n.Name]
	existing, _ := previous.AsClass()
	if existing != nil && existing.IsModule && ranLast(existing, n.Digest) {
		return object.ClassValue(existing), nil
	}
	if !bound && len(fr.Lexical) == 0 {
		if native := in.libraryOpens(fr, n.Name); native != nil {
			// A library reopens the module Go defined, on a copy, as it
			// would one a script defined: see libraryOpens.
			mod := native.Copy()
			mod.Digest = "+" + n.Digest
			if err := in.evalBound(mod, native, body, fr, previous, bound); err != nil {
				return object.Value{}, err
			}
			return object.ClassValue(mod), nil
		}
	}
	if _, builtin := object.ObjectClass.Consts[n.Name]; builtin && len(fr.Lexical) == 0 {
		return object.Value{}, in.raise(object.CameoError, n.Line(), "cannot redefine the builtin module %s", n.Name)
	}
	if hostDefined(previous) {
		return object.Value{}, in.raise(object.CameoError, n.Line(), "cannot redefine the module %s, which the host defines", n.Name)
	}
	var mod *object.Class
	switch {
	case existing != nil && !existing.IsModule:
		return object.Value{}, in.raise(object.TypeError, n.Line(), "%s is not a module", n.Name)
	case existing != nil:
		mod = existing.Copy()
		mod.Digest = existing.Digest + "+" + n.Digest
	default:
		mod = object.NewModule(n.Name)
		mod.Digest = n.Digest
		if len(fr.Lexical) > 0 {
			mod.Lexical = fr.Lexical[len(fr.Lexical)-1]
		}
	}
	if err := in.evalBound(mod, existing, body, fr, previous, bound); err != nil {
		return object.Value{}, err
	}
	return object.ClassValue(mod), nil
}

// libraryOpens returns the module Go defined at the top level under name,
// when the code in fr is a library's, written in cameo, and the program
// has no module of that name of its own yet; nil otherwise. A library
// opens such a module to add to it, `module M` or `class M::C` in its
// source where its Go package defined M, as a script reopens a module it
// defined: on a copy, which the program binds to the name in its own
// constants, so the module every program in the process shares stays as
// Go defined it and other programs see none of the library. A script
// still cannot: the core and the host's modules are not a script's to
// change. A class Go defined at the top level is not opened so, since
// its instances, which Go makes, would keep the class Go defined, without
// what a copy added; one inside the module, M::C, reopens on the
// copy as any class bound in a module does, which works where Go makes
// its instances of the class new was called on.
func (in *Interp) libraryOpens(fr *Frame, name string) *object.Class {
	if fr.File == "" {
		return nil
	}
	if _, own := in.consts[name]; own {
		return nil
	}
	v, ok := object.ObjectClass.Consts[name]
	if !ok {
		return nil
	}
	mod, ok := v.AsClass()
	if !ok || !mod.IsModule || mod.Digest != "" {
		return nil
	}
	return mod
}

// scopeDigest names the library a copy libraryOpens made belongs to.
func scopeDigest(fr *Frame) string { return "lib:" + fr.File }

// ranLast returns whether the definition whose digest is given is the
// last one that ran on cls: its first, or the last that reopened it.
func ranLast(cls *object.Class, digest string) bool {
	return cls.Digest == digest || strings.HasSuffix(cls.Digest, "+"+digest)
}

// evalBound binds cls to its name and runs its body, with the fields cls
// had from reopened as fields the body may declare again. When the body
// raises, the name is bound to previous again, or to nothing when it
// was not bound.
func (in *Interp) evalBound(cls, reopened *object.Class, body bodyFn, fr *Frame, previous object.Value, bound bool) error {
	in.bindConst(fr, cls.Name, object.ClassValue(cls))
	if err := in.evalClassBody(cls, reopened, body, fr); err != nil {
		if bound {
			in.bindConst(fr, cls.Name, previous)
		} else {
			delete(in.constTable(fr), cls.Name)
			if len(fr.Lexical) == 0 {
				in.changedTop()
			}
		}
		return err
	}
	return nil
}

// subclassRefused is syntax.SubclassRefused for the builtin class super,
// which the checker sees only at the top level.
func subclassRefused(super *object.Class) (string, bool) {
	if super != object.BasicObjectClass {
		return "", false
	}
	return syntax.SubclassRefused(super.Name)
}

// hostDefined returns whether v is a module the host defined: a class
// value without the digest every definition in a script has.
func hostDefined(v object.Value) bool {
	cls, ok := v.AsClass()
	return ok && cls.IsModule && cls.Digest == ""
}

// evalClassBody runs a class or module body with the class as self and as
// the target of def, and with the class added to the lexical scopes.
// reopened is the class cls is a copy of, or nil.
func (in *Interp) evalClassBody(cls, reopened *object.Class, body bodyFn, fr *Frame) error {
	lexical := append(append([]*object.Class{}, fr.Lexical...), cls)
	bodyFrame := &Frame{Self: object.ClassValue(cls), Lexical: lexical, DefTarget: cls, Reopened: reopened, File: fr.File}
	bodyEnv := NewEnv(nil)
	cls.Open = true
	defer func() { cls.Open = false }()
	if in.dbg != nil {
		// A class body is a frame of its own, as in Ruby, so next at
		// the class statement steps over it.
		in.dbg.enter("<class:"+cls.Name+">", bodyEnv, bodyFrame)
		defer in.dbg.leave()
	}
	_, err := body(bodyEnv, bodyFrame)
	return err
}

// frameIn is scopedFrame once the scope is evaluated to v.
func (in *Interp) frameIn(v object.Value, fr *Frame, line int) (*Frame, error) {
	mod, ok := v.AsClass()
	if !ok {
		return nil, in.raise(object.TypeError, line, "%s is not a class/module", typeName(v))
	}
	// A library defines inside a module Go defined in the copy the
	// program keeps of it (libraryOpens).
	if native := in.libraryOpens(fr, mod.Name); native == mod {
		mod = native.Copy()
		mod.Digest = "+" + scopeDigest(fr)
		in.bindConst(&Frame{}, mod.Name, object.ClassValue(mod))
	}
	// A builtin module, or a module or class the host registered, is
	// shared by every program in the process: nothing is defined in it.
	if mod.Digest == "" || strings.HasPrefix(mod.Digest, "host:") {
		return nil, in.raise(object.CameoError, line, "cannot define anything inside %s, which the script did not define", mod.QualifiedName())
	}
	out := *fr
	out.Lexical = append(append([]*object.Class{}, fr.Lexical...), mod)
	return &out, nil
}

// alias gives the method old the second name name.
func (in *Interp) alias(name, old string, fr *Frame, line int) (object.Value, error) {
	target := fr.DefTarget
	m := target.Lookup(old)
	if m == nil {
		return object.Value{}, in.raise(object.NameError, line, "undefined method '%s' for %s", old, target.QualifiedName())
	}
	if _, taken := target.Methods[name]; taken {
		return object.Value{}, in.raise(object.CameoError, line, "method %s is already defined in %s", name, target.QualifiedName())
	}
	alias := *m
	alias.Name = name
	if alias.AliasOf == "" {
		alias.AliasOf = m.Name
	}
	target.SetMethod(&alias)
	if target == in.mainClass {
		in.changedTop()
	}
	return object.Nil, nil
}
