package object

import (
	"fmt"
	"slices"
)

// WireHook carries an instance of a class Go defines through the
// envelope: to a dump, Marshal.dump and to_value_proto. Such a class has
// no digest to make a protobuf message of its own by. Save is what the
// instance holds as a value the envelope carries; Load makes the instance
// again, finding a class that value names through classNamed. A message
// Load reads may be written by anyone, so Load refuses what the class's
// code could not have saved. A handle, whose state changes, has a
// StateHook instead.
type WireHook struct {
	Save func(self Value) (Value, error)
	Load func(state Value, classNamed func(name, digest string) *Class) (Value, error)
}

// ByFields gives each of the classes the WireHook of a class whose
// instances are values and hold their Fields alone. valid says whether
// a loaded instance has the fields the class's code reads.
func ByFields(valid func(self Value) bool, classes ...*Class) {
	for _, cls := range classes {
		cls.Wire = &WireHook{
			Save: func(self Value) (Value, error) {
				fields := self.Instance().Fields
				out := make([]Value, len(fields))
				for i, f := range fields {
					if out[i] = f; f.IsZero() {
						out[i] = Nil
					}
				}
				return NewList(out...), nil
			},
			Load: func(state Value, _ func(string, string) *Class) (Value, error) {
				if l, ok := state.AsList(); ok {
					if v := InstanceValue(&Instance{Cls: cls, Fields: l.Elems}); valid(v) {
						return v, nil
					}
				}
				return Value{}, fmt.Errorf("not the fields of %s", cls.QualifiedName())
			},
		}
	}
}

// FieldKinds are the kinds a field may hold.
type FieldKinds []Kind

// The kinds of the fields of the built-in value classes.
var (
	TextKinds   = FieldKinds{KindString, KindASCII}
	NumberKinds = FieldKinds{KindInt, KindBig, KindFloat}
)

// HasFields says an instance has one field of each of the kinds given,
// in order; no FieldKinds at a position allows any value.
func HasFields(fields ...FieldKinds) func(Value) bool {
	return func(self Value) bool {
		held := self.Instance().Fields
		if len(held) != len(fields) {
			return false
		}
		for i, kinds := range fields {
			if kinds != nil && !slices.Contains(kinds, held[i].Kind()) {
				return false
			}
		}
		return true
	}
}
