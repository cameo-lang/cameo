package object

import "fmt"

// WireHook carries an instance of a class Go defines through the
// envelope: to a dump, Marshal.dump and to_value_proto. Such a class has
// no declared fields to make a protobuf message of. Save is what the
// instance holds as a value the envelope carries; Load makes the instance
// again, finding a class that value names through classNamed. A handle,
// whose state changes, has a StateHook instead.
type WireHook struct {
	Save func(self Value) (Value, error)
	Load func(state Value, classNamed func(name, digest string) *Class) (Value, error)
}

// ByFields gives each of the classes the WireHook of a class whose
// instances are values and hold their Fields alone.
func ByFields(classes ...*Class) {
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
				l, ok := state.AsList()
				if !ok {
					return Value{}, fmt.Errorf("the fields of %s are a list", cls.QualifiedName())
				}
				return InstanceValue(&Instance{Cls: cls, Fields: l.Elems}), nil
			},
		}
	}
}
