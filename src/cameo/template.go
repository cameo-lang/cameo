package cameo

import (
	"sort"

	"github.com/cameo-lang/cameo/src/lib/erb"
)

// LoadTemplate loads the template at path, an .ecameo file, as
// LoadTemplateFromString does: env's LoadFile reads it.
func LoadTemplate(path string, locals map[string]any, env Env) (*Program, error) {
	if env == nil {
		return nil, ErrNoEnv
	}
	src, err := env.LoadFile(path)
	if err != nil {
		return nil, err
	}
	return LoadTemplateFromString(path, src, locals, env)
}

// LoadTemplateFromString parses src, an ERB template whose code is cameo,
// as a program that prints what it renders when it runs. locals are its
// variables, by name, each converted as ToValue converts it: the host
// takes its input apart and names what the template reads. <%= value %>
// writes value HTML-escaped unless it is HTML.safe; see package erb.
func LoadTemplateFromString(file, src string, locals map[string]any, env Env) (*Program, error) {
	names := make([]string, 0, len(locals))
	for name := range locals {
		names = append(names, name)
	}
	sort.Strings(names)
	script, err := erb.Script(src, names)
	if err != nil {
		return nil, err
	}
	p, err := LoadFromString(file, script, env)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		v, err := p.ToValue(locals[name])
		if err != nil {
			return nil, err
		}
		p.in.BindTop(name, v)
	}
	return p, nil
}
