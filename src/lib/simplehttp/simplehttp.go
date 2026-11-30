// Package simplehttp is Simple::HTTP, the simple-http gem
// (github.com/radiospiel/simple-http) written in cameo: simple_http.cameo,
// which require "simple/http" runs.
//
// The library does not use net/http's classes. It sends its requests
// through net/http's transport, with Cameo::SimpleHTTP.request, under a
// permission of its own: a program that allows simple/http
// (AllowIO("simple/http")) lets a script make any request Simple::HTTP
// makes, to any URL, and Cameo::SimpleHTTP.request answers there too; it
// keeps net/http closed, whose require still needs net/http allowed, and
// with it the lower layer: proxies, TLS settings, bodies in pieces.
// AllowIO("network") allows both.
package simplehttp

import (
	_ "embed"
	"unicode/utf8"

	nethttp "github.com/cameo-lang/cameo/src/lib/net/http"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/stdlib"
	"github.com/cameo-lang/cameo/src/str"
)

// Source is the library.
//
//go:embed simple_http.cameo
var Source string

// library is the name the library is required by, and allowed by.
const library = "simple/http"

var transport = object.NewModule("SimpleHTTP")

// Install defines Cameo::SimpleHTTP, the transport simple_http.cameo sends
// with. lib.Install calls it once.
func Install() {
	transport.Lexical = object.CameoModule
	object.CameoModule.Consts["SimpleHTTP"] = object.ClassValue(transport)
	// request(verb, url, headers, body) sends one request and returns
	// [status, message, headers, body]: the headers by lower-case name,
	// the body a String, nil for a HEAD's.
	transport.DefineSingleton("request", 4, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		verb, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		url, err := stdlib.WantString(ctx, a[1])
		if err != nil {
			return object.Value{}, err
		}
		r := nethttp.Request{Method: verb, URL: url}
		if m, ok := a[2].AsMap(); ok {
			for i, k := range m.Keys() {
				v, err := ctx.ToS(m.Values()[i])
				if err != nil {
					return object.Value{}, err
				}
				r.Headers = append(r.Headers, [2]string{k.Str(), v})
			}
		} else if !a[2].IsNil() {
			return object.Value{}, ctx.Raise(object.TypeError, "no implicit conversion of %s into Hash", stdlib.KindName(a[2]))
		}
		if !a[3].IsNil() {
			body, err := stdlib.WantString(ctx, a[3])
			if err != nil {
				return object.Value{}, err
			}
			r.Body = &body
		}
		reply, err := nethttp.Do(ctx, library, r)
		if err != nil {
			return object.Value{}, err
		}
		headers := object.NewMapBuilder()
		for _, h := range reply.Headers {
			headers.Set(object.NewString(h[0], str.UTF8), object.NewString(h[1], str.UTF8))
		}
		body := object.Nil
		if verb != "HEAD" {
			body = object.Bytes(reply.Body)
			if utf8.Valid(reply.Body) {
				body = object.NewString(string(reply.Body), str.UTF8)
			}
		}
		return object.NewList(object.Int(int64(reply.Status)), object.NewString(reply.Message, str.UTF8), object.MapValue(headers.Map()), body), nil
	})
}
