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
//
// A script sends a key it does not hold: it writes the name of a secret
// the Go host keeps into a header's value, as $$(name), and the request
// sends what the host puts in its place for the host of the request's URL
// (Program.HeaderSecrets).
package simplehttp

import (
	_ "embed"
	"net/netip"
	neturl "net/url"
	"strings"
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

// secretsHost is what the interpreter gives a request: what the Go host
// replaces the names of its secrets with in a header's value
// (Program.HeaderSecrets), nil when it gave none. eval.Interp implements
// it.
type secretsHost interface {
	HeaderSecrets() func(host, value string) (string, error)
}

// secretMark is how the name of a secret starts in a header's value:
// $$(name). A value without it is not shown to the host.
const secretMark = "$$("

// withSecrets returns value, the value of the header name of a request to
// rawURL, as it is sent: with the host's secrets in the place of their
// names, when the value names one, the host keeps secrets, and the request
// goes over https or to the machine itself. Any other value is sent as the
// script wrote it, so that no secret goes out in clear text, and none to a
// program that has none.
func withSecrets(ctx object.Context, rawURL, name, value string) (string, error) {
	if !strings.Contains(value, secretMark) {
		return value, nil
	}
	h, ok := ctx.(secretsHost)
	if !ok || h.HeaderSecrets() == nil {
		return value, nil
	}
	u, err := neturl.Parse(rawURL)
	if err != nil {
		// The transport raises for the URL.
		return value, nil
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && isThisMachine(host)) {
		return value, nil
	}
	sent, err := h.HeaderSecrets()(host, value)
	if err != nil {
		return "", ctx.Raise(object.RuntimeError, "simple/http: the secrets of the header %s: %v", name, err)
	}
	return sent, nil
}

// isThisMachine returns whether host names the machine the program runs
// on: localhost or a loopback address, which a request reaches without
// crossing a network.
func isThisMachine(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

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
				if v, err = withSecrets(ctx, url, k.Str(), v); err != nil {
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
