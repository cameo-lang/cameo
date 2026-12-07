package erb

import (
	"strings"
	"sync"

	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/stdlib"
	"github.com/cameo-lang/cameo/src/str"
)

var (
	// Module is HTML: safe, escape and json, and the classes below.
	Module = object.NewModule("HTML")
	// SafeString is HTML::SafeString, text a template writes as it is.
	// Its instance holds the text as its Message, a string; to_s returns
	// it.
	SafeString = object.NewClass("SafeString", object.ObjectClass)
	// Buffer is HTML::Buffer, what a compiled template writes to: a
	// handle, which changes, as a StringIO does.
	Buffer = object.NewClass("Buffer", object.ObjectClass)
	// ERBClass is ERB. Its new and result_with_hash run code, so the
	// evaluator defines them; Install defines ERB::Util.
	ERBClass = object.NewClass("ERB", object.ObjectClass)
)

// buffer is an HTML::Buffer's state.
type buffer struct {
	mu sync.Mutex
	b  strings.Builder
}

// Safe returns text as an HTML::SafeString.
func Safe(text string) object.Value {
	return object.InstanceValue(&object.Instance{Cls: SafeString, Message: text})
}

// SafeText returns the text of v and true when v is an HTML::SafeString.
func SafeText(v object.Value) (string, bool) {
	if v.Kind() != object.KindInstance || v.Instance().Cls != SafeString {
		return "", false
	}
	s, _ := v.Instance().Message.(string)
	return s, true
}

// Escape returns s with & < > " and ' escaped, as Ruby's
// ERB::Util.html_escape does.
func Escape(s string) string {
	return htmlEscaper.Replace(s)
}

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")

// Text returns v as a template writes it: an HTML::SafeString as it is, a
// String, a Symbol, a number, true, false and nil escaped. It raises a
// TypeError for any other value, such as an Array, whose to_s is not text
// a page shows.
func Text(ctx object.Context, who string, v object.Value) (string, error) {
	if s, ok := SafeText(v); ok {
		return s, nil
	}
	switch v.Kind() {
	case object.KindString, object.KindBytes, object.KindASCII, object.KindSymbol:
		return Escape(string(v.Str())), nil
	case object.KindNil:
		return "", nil
	case object.KindBool, object.KindInt, object.KindFloat, object.KindBig:
		s, err := ctx.ToS(v)
		return Escape(s), err
	}
	return "", ctx.Raise(object.TypeError, "%s takes a String, a Symbol, a number, true, false, nil or HTML.safe(text), not %s", who, stdlib.KindName(v))
}

// Install defines HTML, HTML::SafeString, HTML::Buffer and ERB::Util.
// lib.Install calls it once.
func Install() {
	object.DefineNative("HTML", object.ClassValue(Module))
	object.DefineNative("ERB", object.ClassValue(ERBClass))
	for name, c := range map[string]*object.Class{"SafeString": SafeString, "Buffer": Buffer} {
		c.Lexical = Module
		Module.Consts[name] = object.ClassValue(c)
	}

	Module.DefineSingleton("safe", 1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if _, ok := SafeText(args[0]); ok {
			return args[0], nil
		}
		switch args[0].Kind() {
		case object.KindString, object.KindBytes, object.KindASCII, object.KindSymbol:
			return Safe(string(args[0].Str())), nil
		}
		return object.Value{}, ctx.Raise(object.TypeError, "HTML.safe takes a String, not %s", stdlib.KindName(args[0]))
	})
	Module.DefineSingleton("escape", 1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		s, err := Text(ctx, "HTML.escape", args[0])
		if err != nil {
			return object.Value{}, err
		}
		return Safe(s), nil
	})
	Module.DefineSingleton("json", 1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		json, ok := ctx.Const("JSON")
		if !ok {
			json, ok = object.ObjectClass.Consts["JSON"]
		}
		if !ok {
			return object.Value{}, ctx.Raise(object.NameError, "HTML.json needs JSON")
		}
		data, err := ctx.Call(json, "generate", args[0])
		if err != nil {
			return object.Value{}, err
		}
		s, err := stdlib.WantString(ctx, data)
		if err != nil {
			return object.Value{}, err
		}
		return Safe(ScriptSafe(s)), nil
	})

	text := func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		s, _ := SafeText(self)
		return object.NewString(s, str.UTF8), nil
	}
	SafeString.Define("to_s", 0, text)
	SafeString.Define("to_str", 0, text)
	SafeString.Define("inspect", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		s, _ := SafeText(self)
		q, err := ctx.Inspect(object.NewString(s, str.UTF8))
		if err != nil {
			return object.Value{}, err
		}
		return object.NewString("HTML.safe("+q+")", str.UTF8), nil
	})
	SafeString.Define("==", 1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		a, _ := SafeText(self)
		b, ok := SafeText(args[0])
		return object.Bool(ok && a == b), nil
	})
	SafeString.Define("length", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		s, _ := SafeText(self)
		return object.Int(int64(len([]rune(s)))), nil
	})
	// + joins two pieces of a page: what it adds is escaped unless it is
	// safe too, so the result stays safe.
	SafeString.Define("+", 1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		a, _ := SafeText(self)
		b, err := Text(ctx, "HTML::SafeString#+", args[0])
		if err != nil {
			return object.Value{}, err
		}
		return Safe(a + b), nil
	})

	Buffer.DefineSingleton("new", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.InstanceValue(&object.Instance{Cls: Buffer, Message: &buffer{}}), nil
	})
	state := func(v object.Value) *buffer { return v.Instance().Message.(*buffer) }
	Buffer.Define("text", 1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		s, err := stdlib.WantString(ctx, args[0])
		if err != nil {
			return object.Value{}, err
		}
		b := state(self)
		b.mu.Lock()
		b.b.WriteString(s)
		b.mu.Unlock()
		return object.Nil, nil
	})
	Buffer.Define("value", 1, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		s, err := Text(ctx, "<%= %>", args[0])
		if err != nil {
			return object.Value{}, err
		}
		b := state(self)
		b.mu.Lock()
		b.b.WriteString(s)
		b.mu.Unlock()
		return object.Nil, nil
	})
	Buffer.Define("result", 0, func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		b := state(self)
		b.mu.Lock()
		defer b.mu.Unlock()
		return Safe(b.b.String()), nil
	})

	util := object.NewModule("Util")
	util.Lexical = ERBClass
	ERBClass.Consts["Util"] = object.ClassValue(util)
	escape := func(ctx object.Context, self object.Value, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		s, err := Text(ctx, "ERB::Util.html_escape", args[0])
		if err != nil {
			return object.Value{}, err
		}
		return object.NewString(s, str.UTF8), nil
	}
	util.DefineSingleton("html_escape", 1, escape)
	util.DefineSingleton("h", 1, escape)
}

// ScriptSafe returns JSON with < > & U+2028 and U+2029 escaped, so that it
// is safe inside a <script> element.
func ScriptSafe(json string) string {
	return scriptEscaper.Replace(json)
}

var scriptEscaper = strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "&", `\u0026`, "\u2028", `\u2028`, "\u2029", `\u2029`)
