package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/cameo-lang/cameo/src/cameo"
)

// render prints what the template at path, an .ecameo file, renders with
// locals, its variables by name, and returns the process exit status.
func render(path string, locals map[string]any, stdout, stderr io.Writer) int {
	src, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	prog, err := cameo.LoadTemplateFromString(path, string(src), locals, hostEnv(stdout, stderr))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := prog.Run(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// jsonLocals returns object, a JSON object, as a template's locals: its
// keys their names. "" is no locals.
func jsonLocals(object string) (map[string]any, error) {
	locals := map[string]any{}
	if object == "" {
		return locals, nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(object)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("the locals are not JSON: %w", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("the locals are a JSON object, whose keys name them")
	}
	for k, e := range m {
		locals[k] = fromJSON(e)
	}
	return locals, nil
}

// fromJSON returns v, decoded with UseNumber, with each number an int64
// when it is whole and fits, else a float64.
func fromJSON(v any) any {
	switch v := v.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		f, _ := v.Float64()
		return f
	case []any:
		for i, e := range v {
			v[i] = fromJSON(e)
		}
	case map[string]any:
		for k, e := range v {
			v[k] = fromJSON(e)
		}
	}
	return v
}
