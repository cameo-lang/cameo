package http

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cameo-lang/cameo/src/lib/uri"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/stdlib"
)

// The request classes: Net::HTTPGenericRequest, Net::HTTPRequest and
// Net::HTTP::Get and kin, each with its METHOD and whether a request and a
// response of it have a body. A request's fields are its method, path, the
// URI it was made from, its headers (a map of lower-case names to values,
// several joined by ", " as Ruby's [] returns them) and its body.

var (
	genericRequestClass = object.NewClass("HTTPGenericRequest", object.ObjectClass)
	requestClass        = object.NewClass("HTTPRequest", genericRequestClass)
	headerModule        = object.NewModule("HTTPHeader")
	requestClasses      = map[string]*object.Class{}
)

// verbs are Ruby's request classes: the method, and whether a request and
// a response of it carry a body.
var verbs = []struct {
	name, method     string
	reqBody, resBody bool
}{
	{"Get", "GET", false, true}, {"Head", "HEAD", false, false}, {"Post", "POST", true, true}, {"Put", "PUT", true, true},
	{"Delete", "DELETE", false, true}, {"Options", "OPTIONS", false, true}, {"Trace", "TRACE", false, true},
	{"Patch", "PATCH", true, true}, {"Propfind", "PROPFIND", true, true}, {"Proppatch", "PROPPATCH", true, true},
	{"Mkcol", "MKCOL", true, true}, {"Copy", "COPY", false, true}, {"Move", "MOVE", false, true}, {"Lock", "LOCK", true, true},
	{"Unlock", "UNLOCK", true, true},
}

const (
	rMethod = iota
	rPath
	rURI
	rHeaders
	rBody
	rDecode
	rRequestHasBody
	rResponseHasBody
	rFieldCount
)

// headers are a request's or response's header fields by lower-case name.
//
// A field may have several values, as a response's Set-Cookie does:
// [] and each_header join them with ", ", get_fields and to_hash keep
// them apart, as Ruby's Net::HTTPHeader does.
type headers struct {
	names  []string
	values map[string][]string
}

func newHeaders() *headers { return &headers{values: map[string][]string{}} }

// Set makes value the field's only value.
func (h *headers) Set(name, value string) {
	key := strings.ToLower(name)
	if _, ok := h.values[key]; !ok {
		h.names = append(h.names, key)
	}
	h.values[key] = []string{value}
}

// Append adds value to the field's values.
func (h *headers) Append(name, value string) {
	key := strings.ToLower(name)
	if _, ok := h.values[key]; !ok {
		h.names = append(h.names, key)
	}
	h.values[key] = append(h.values[key], value)
}

// Get is the field's values joined with ", ", as [] returns them.
func (h *headers) Get(name string) (string, bool) {
	v, ok := h.values[strings.ToLower(name)]
	return strings.Join(v, ", "), ok
}

// Fields are the field's values, nil when it has none.
func (h *headers) Fields(name string) []string {
	return h.values[strings.ToLower(name)]
}

func (h *headers) Has(name string) bool { _, ok := h.Get(name); return ok }

func (h *headers) Delete(name string) {
	key := strings.ToLower(name)
	if _, ok := h.values[key]; !ok {
		return
	}
	delete(h.values, key)
	for i, n := range h.names {
		if n == key {
			h.names = append(h.names[:i], h.names[i+1:]...)
			break
		}
	}
}

// Add reads a Hash of header fields, as initheader and the verbs take it.
func (h *headers) Add(ctx object.Context, v object.Value) error {
	m, ok := v.AsMap()
	if !ok {
		return ctx.Raise(object.TypeError, "no implicit conversion of %s into Hash", stdlib.KindName(v))
	}
	for i, k := range m.Keys() {
		name, err := stdlib.WantString(ctx, k)
		if err != nil {
			return err
		}
		val := m.Values()[i]
		if val.IsNil() {
			h.Delete(name)
			continue
		}
		s, err := headerValue(ctx, val)
		if err != nil {
			return err
		}
		h.Set(name, s)
	}
	return nil
}

// headerValue is a header value as a String: a String as it is, an Array
// joined with ", ", anything else through to_s.
func headerValue(ctx object.Context, v object.Value) (string, error) {
	if l, ok := v.AsList(); ok {
		parts := make([]string, len(l.Elems))
		for i, e := range l.Elems {
			s, err := ctx.ToS(e)
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		return checkCRLF(ctx, strings.Join(parts, ", "))
	}
	s, err := ctx.ToS(v)
	if err != nil {
		return "", err
	}
	return checkCRLF(ctx, s)
}

// checkCRLF refuses a header value with a line break in it, which would
// end the field early, as Ruby's []= does.
func checkCRLF(ctx object.Context, s string) (string, error) {
	if strings.ContainsAny(s, "\r\n") {
		return "", ctx.Raise(object.ArgumentError, "header field value cannot include CR/LF")
	}
	return s, nil
}

// toMap is the headers as the instance keeps them: a field's values
// joined by a newline, which no value holds (checkCRLF).
func (h *headers) toMap() object.Value {
	b := object.NewMapBuilder()
	for _, n := range h.names {
		b.Set(utf8String(n), utf8String(strings.Join(h.values[n], "\n")))
	}
	return object.MapValue(b.Map())
}

func headersOf(v object.Value) *headers {
	h := newHeaders()
	m, ok := v.AsMap()
	if !ok {
		return h
	}
	for i, k := range m.Keys() {
		for _, v := range strings.Split(m.Values()[i].Str(), "\n") {
			h.Append(k.Str(), v)
		}
	}
	return h
}

// request is a request as Go reads it.
type request struct {
	cls     *object.Class
	method  string
	path    string
	uri     *uri.Components
	headers *headers
	// body is the String the request sends, Nil for none; stream is the
	// object body_stream= gave, read when the request is sent, Nil for
	// none. A request has one or the other.
	body   object.Value
	stream object.Value
	// decode is decode_content: the response's gzip or deflate body is
	// inflated. It is true unless the headers the request was made with
	// named an Accept-Encoding of their own, as Ruby's is.
	decode bool
	// reqBody and resBody say whether the request and its response carry
	// a body: the class's, or what HTTPGenericRequest.new was given.
	reqBody, resBody bool
}

// requestStream is what a request keeps beside its fields: the object
// body_stream= gave, which is not a field's scalar.
type requestStream struct{ v object.Value }

// bodyString is the request's body as Go bytes, and false for none.
func (r *request) bodyString() (string, bool) {
	if r.body.IsZero() || r.body.IsNil() {
		return "", false
	}
	return r.body.Str(), true
}

// newRequest is Net::HTTP::Get.new and kin: the default headers Ruby
// sends, and the Host of a URI.
func newRequest(cls *object.Class, method, path string, u *uri.Components) *request {
	r := &request{cls: cls, method: method, path: path, uri: u, headers: newHeaders(), body: object.Nil, stream: object.Nil, resBody: true}
	if v, ok := cls.Consts["RESPONSE_HAS_BODY"]; ok {
		r.resBody = v.Truthy()
	}
	if v, ok := cls.Consts["REQUEST_HAS_BODY"]; ok {
		r.reqBody = v.Truthy()
	}
	r.decode = r.resBody && method != "HEAD"
	r.headers.Set("accept-encoding", "gzip;q=1.0,deflate;q=0.6,identity;q=0.3")
	r.headers.Set("accept", "*/*")
	r.headers.Set("user-agent", "Ruby")
	if u != nil && u.Host != "" {
		host := u.Host
		if u.HasPort && !(u.Scheme == "https" && u.Port == 443 || u.Scheme == "http" && u.Port == 80) {
			host += ":" + strconv.FormatInt(u.Port, 10)
		}
		r.headers.Set("host", host)
	}
	return r
}

func (r *request) value() object.Value {
	fields := make([]object.Value, len(r.cls.Fields))
	fields[rMethod] = utf8String(r.method)
	fields[rPath] = utf8String(r.path)
	fields[rURI] = object.Nil
	if r.uri != nil {
		fields[rURI] = utf8String(uriString(*r.uri))
	}
	fields[rHeaders] = r.headers.toMap()
	fields[rBody] = object.Nil
	if !r.body.IsZero() {
		fields[rBody] = r.body
	}
	fields[rDecode] = object.Bool(r.decode)
	fields[rRequestHasBody] = object.Bool(r.reqBody)
	fields[rResponseHasBody] = object.Bool(r.resBody)
	inst := &object.Instance{Cls: r.cls, Fields: fields}
	if !r.stream.IsZero() && !r.stream.IsNil() {
		inst.Message = &requestStream{r.stream}
	}
	return object.InstanceValue(inst)
}

// uriString is the URI a request was made from, as a String.
func uriString(u uri.Components) string {
	var b strings.Builder
	b.WriteString(u.Scheme + "://")
	if u.Userinfo != "" {
		b.WriteString(u.Userinfo + "@")
	}
	b.WriteString(u.Host)
	if u.HasPort && !(u.Scheme == "https" && u.Port == 443 || u.Scheme == "http" && u.Port == 80) {
		b.WriteString(":" + strconv.FormatInt(u.Port, 10))
	}
	b.WriteString(u.Path)
	if u.Query != "" {
		b.WriteString("?" + u.Query)
	}
	if u.Fragment != "" {
		b.WriteString("#" + u.Fragment)
	}
	return b.String()
}

func requestOf(v object.Value) (*request, bool) {
	inst, ok := v.AsInstance()
	if !ok || !inst.Cls.IsA(genericRequestClass) {
		return nil, false
	}
	f := inst.Fields
	r := &request{cls: inst.Cls, method: f[rMethod].Str(), path: f[rPath].Str(), headers: headersOf(f[rHeaders]), body: f[rBody], stream: object.Nil}
	r.decode, _ = f[rDecode].AsBool()
	r.reqBody, _ = f[rRequestHasBody].AsBool()
	r.resBody, _ = f[rResponseHasBody].AsBool()
	if st, ok := inst.Message.(*requestStream); ok {
		r.stream = st.v
	}
	if !f[rURI].IsNil() {
		if c, ok := parseURI(f[rURI].Str()); ok {
			r.uri = &c
		}
	}
	return r, true
}

// parseURI reads a URI string without a Context: a request keeps the URI
// it was made from as text.
func parseURI(s string) (uri.Components, bool) {
	v, err := uri.Parse(quietContext{}, s)
	if err != nil {
		return uri.Components{}, false
	}
	return uri.Of(v)
}

// uriOf reads a URI argument: a URI::HTTP, or a String parsed as one.
func uriOf(v object.Value) (*uri.Components, bool) {
	if c, ok := uri.Of(v); ok {
		return &c, c.Host != ""
	}
	if s, ok := v.AsString(); ok {
		if c, ok := parseURI(s); ok && c.Host != "" {
			return &c, true
		}
	}
	return nil, false
}

// connOf is the connection a URI names.
func connOf(u *uri.Components) conn {
	ssl := u.Scheme == "https"
	var port *int64
	if u.HasPort {
		p := u.Port
		port = &p
	}
	// An IPv6 literal is the address without the URI's brackets.
	return newConn(strings.TrimSuffix(strings.TrimPrefix(u.Host, "["), "]"), port, ssl)
}

// formData is URI.encode_www_form of a Hash or an Array of pairs, with sep
// between the pairs.
func formData(ctx object.Context, v object.Value, sep string) (string, error) {
	var pairs [][2]object.Value
	if m, ok := v.AsMap(); ok {
		for i, k := range m.Keys() {
			pairs = append(pairs, [2]object.Value{k, m.Values()[i]})
		}
	} else {
		elems, err := stdlib.ToList(ctx, v)
		if err != nil {
			return "", err
		}
		for _, e := range elems {
			kv, err := stdlib.ToList(ctx, e)
			if err != nil {
				return "", err
			}
			pair := [2]object.Value{object.Nil, object.Nil}
			copy(pair[:], kv)
			pairs = append(pairs, pair)
		}
	}
	var out []string
	for _, kv := range pairs {
		k, err := ctx.ToS(kv[0])
		if err != nil {
			return "", err
		}
		if l, ok := kv[1].AsList(); ok {
			for _, w := range l.Elems {
				ws, err := ctx.ToS(w)
				if err != nil {
					return "", err
				}
				out = append(out, uri.Encode(k)+"="+uri.Encode(ws))
			}
			continue
		}
		if kv[1].IsNil() {
			out = append(out, uri.Encode(k))
			continue
		}
		vs, err := ctx.ToS(kv[1])
		if err != nil {
			return "", err
		}
		out = append(out, uri.Encode(k)+"="+uri.Encode(vs))
	}
	return strings.Join(out, sep), nil
}

// installRequests defines the request classes and the header methods
// requests and responses share.
func installRequests() {
	for _, c := range []*object.Class{genericRequestClass, requestClass, headerModule} {
		c.Lexical = netModule
		netModule.Consts[c.Name] = object.ClassValue(c)
	}
	declare(genericRequestClass, []struct{ name, typ string }{{"method", "string"}, {"path", "string"}, {"uri", "string"}})
	genericRequestClass.FieldIndex["headers"] = len(genericRequestClass.Fields)
	genericRequestClass.Fields = append(genericRequestClass.Fields, mapField(genericRequestClass, "headers"))
	declare(genericRequestClass, []struct{ name, typ string }{{"body", "bytes"}, {"decode_content", "bool"}, {"request_has_body", "bool"}, {"response_has_body", "bool"}})
	inherit(requestClass)
	genericRequestClass.Include(headerModule)
	for _, v := range verbs {
		c := object.NewClass(v.name, requestClass)
		c.Lexical = httpClass
		httpClass.Consts[v.name] = object.ClassValue(c)
		inherit(c)
		c.Consts["METHOD"] = utf8String(v.method)
		c.Consts["REQUEST_HAS_BODY"] = object.Bool(v.reqBody)
		c.Consts["RESPONSE_HAS_BODY"] = object.Bool(v.resBody)
		requestClasses[v.method] = c
	}

	// HTTPGenericRequest.new(method, request_has_body, response_has_body,
	// uri_or_path, initheader = nil).
	genericRequestClass.DefineSingleton("new", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		a = withKeywords(a, kw)
		if len(a) < 4 || len(a) > 5 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "4..5")
		}
		method, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		var r *request
		if u, ok := uri.Of(a[3]); ok {
			r = newRequest(self.Cls(), strings.ToUpper(method), u.RequestURI, &u)
		} else {
			path, err := stdlib.WantString(ctx, a[3])
			if err != nil {
				return object.Value{}, err
			}
			r = newRequest(self.Cls(), strings.ToUpper(method), path, nil)
		}
		r.reqBody, r.resBody = a[1].Truthy(), a[2].Truthy()
		r.decode = r.resBody && r.method != "HEAD"
		if len(a) == 5 && !a[4].IsNil() {
			if err := r.initHeaders(ctx, a[4]); err != nil {
				return object.Value{}, err
			}
		}
		return r.value(), nil
	})
	// Get.new(uri_or_path, initheader = nil).
	requestClass.DefineSingleton("new", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		a = withKeywords(a, kw)
		if len(a) < 1 || len(a) > 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1..2")
		}
		cls := self.Cls()
		method := "GET"
		if m, ok := cls.Consts["METHOD"]; ok {
			method = m.Str()
		}
		var r *request
		if u, ok := uri.Of(a[0]); ok {
			if u.Host == "" {
				return object.Value{}, ctx.Raise(object.ArgumentError, "not an HTTP URI")
			}
			r = newRequest(cls, method, u.RequestURI, &u)
		} else {
			path, err := stdlib.WantString(ctx, a[0])
			if err != nil {
				return object.Value{}, err
			}
			if path == "" || !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "*") {
				return object.Value{}, ctx.Raise(object.ArgumentError, "HTTP request path is empty")
			}
			r = newRequest(cls, method, path, nil)
		}
		if len(a) == 2 && !a[1].IsNil() {
			if err := r.initHeaders(ctx, a[1]); err != nil {
				return object.Value{}, err
			}
		}
		return r.value(), nil
	})

	g := genericRequestClass
	reader := func(name string, f func(r *request) object.Value) {
		g.Define(name, 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			r, _ := requestOf(self)
			return f(r), nil
		})
	}
	reader("method", func(r *request) object.Value { return utf8String(r.method) })
	reader("path", func(r *request) object.Value { return utf8String(r.path) })
	reader("uri", func(r *request) object.Value {
		if r.uri == nil {
			return object.Nil
		}
		v, err := uri.Parse(quietContext{}, uriString(*r.uri))
		if err != nil {
			return object.Nil
		}
		return v
	})
	reader("body", func(r *request) object.Value { return r.body })
	reader("body_stream", func(r *request) object.Value { return r.stream })
	reader("decode_content", func(r *request) object.Value { return object.Bool(r.decode) })
	reader("request_body_permitted?", func(r *request) object.Value { return object.Bool(r.reqBody) })
	reader("response_body_permitted?", func(r *request) object.Value { return object.Bool(r.resBody) })
	// body_exist? is response_body_permitted?'s obsolete name.
	reader("body_exist?", func(r *request) object.Value { return object.Bool(r.resBody) })
	reader("inspect", func(r *request) object.Value {
		return utf8String("#<" + r.cls.QualifiedName() + " " + r.method + ">")
	})
	// A changed request is a copy; the setters return it.
	update := func(name string, arity int, f func(ctx object.Context, r *request, a []object.Value) error) {
		g.Define(name, arity, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			a = withKeywords(a, kw)
			if len(a) == 0 {
				return object.Value{}, stdlib.ArgError(ctx, 0, "1")
			}
			r, _ := requestOf(self)
			if err := f(ctx, r, a); err != nil {
				return object.Value{}, err
			}
			return r.value(), nil
		})
	}
	// body= and body_stream= each drop the other, as Ruby's do.
	update("body=", 1, func(ctx object.Context, r *request, a []object.Value) error {
		r.stream = object.Nil
		if a[0].IsNil() {
			r.body = object.Nil
			return nil
		}
		if _, err := stdlib.WantString(ctx, a[0]); err != nil {
			return err
		}
		r.body = a[0]
		return nil
	})
	update("body_stream=", 1, func(ctx object.Context, r *request, a []object.Value) error {
		r.body = object.Nil
		r.stream = a[0]
		return nil
	})
	setForm := func(ctx object.Context, r *request, a []object.Value) error {
		sep := "&"
		if len(a) == 2 {
			s, err := stdlib.WantString(ctx, a[1])
			if err != nil {
				return err
			}
			sep = s
		}
		body, err := formData(ctx, a[0], sep)
		if err != nil {
			return err
		}
		r.body, r.stream = utf8String(body), object.Nil
		r.headers.Set("content-type", "application/x-www-form-urlencoded")
		return nil
	}
	update("set_form_data", -1, setForm)
	// set_form(params, enctype = "application/x-www-form-urlencoded",
	// formopt = {}): a urlencoded form, or a multipart one whose fields
	// may be files ([name, value, {filename:, content_type:}]).
	update("set_form", -1, func(ctx object.Context, r *request, a []object.Value) error {
		if len(a) > 3 {
			return stdlib.ArgError(ctx, len(a), "1..3")
		}
		enctype := "application/x-www-form-urlencoded"
		if len(a) >= 2 && !a[1].IsNil() {
			s, err := stdlib.WantString(ctx, a[1])
			if err != nil {
				return err
			}
			enctype = s
		}
		var opt *object.Map
		if len(a) == 3 {
			m, ok := a[2].AsMap()
			if !ok {
				return ctx.Raise(object.TypeError, "no implicit conversion of %s into Hash", stdlib.KindName(a[2]))
			}
			opt = m
		}
		switch strings.ToLower(enctype) {
		case "application/x-www-form-urlencoded":
			body, err := formData(ctx, a[0], "&")
			if err != nil {
				return err
			}
			r.body, r.stream = utf8String(body), object.Nil
			r.headers.Set("content-type", enctype)
		case "multipart/form-data":
			body, boundary, err := multipart(ctx, a[0], opt)
			if err != nil {
				return err
			}
			r.body, r.stream = body, object.Nil
			r.headers.Set("content-type", enctype+"; boundary="+boundary)
		default:
			return ctx.Raise(object.ArgumentError, "invalid enctype: %s", enctype)
		}
		return nil
	})
	update("form_data=", 1, setForm)
	update("basic_auth", 2, func(ctx object.Context, r *request, a []object.Value) error {
		return auth(ctx, r, "authorization", a)
	})
	update("proxy_basic_auth", 2, func(ctx object.Context, r *request, a []object.Value) error {
		return auth(ctx, r, "proxy-authorization", a)
	})
	installHeaderMethods(headerModule, func(v object.Value) *headers {
		r, _ := requestOf(v)
		return r.headers
	}, func(v object.Value, h *headers) object.Value {
		r, _ := requestOf(v)
		r.headers = h
		return r.value()
	})
}

// auth sets a Basic authorization header.
func auth(ctx object.Context, r *request, field string, a []object.Value) error {
	user, err := stdlib.WantString(ctx, a[0])
	if err != nil {
		return err
	}
	pass, err := stdlib.WantString(ctx, a[1])
	if err != nil {
		return err
	}
	r.headers.Set(field, "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))
	return nil
}

// installHeaderMethods defines Net::HTTPHeader's methods on a module a
// request class and the response class include: read reads the headers
// of an instance, write returns the instance with headers changed.
func installHeaderMethods(m *object.Class, read func(v object.Value) *headers, write func(v object.Value, h *headers) object.Value) {
	m.Define("[]", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		name, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		if v, ok := read(self).Get(name); ok {
			return utf8String(v), nil
		}
		return object.Nil, nil
	})
	m.Define("[]=", 2, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		name, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		h := read(self)
		if a[1].IsNil() {
			h.Delete(name)
		} else {
			v, err := headerValue(ctx, a[1])
			if err != nil {
				return object.Value{}, err
			}
			h.Set(name, v)
		}
		return write(self, h), nil
	})
	m.Define("add_field", 2, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		name, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		v, err := headerValue(ctx, a[1])
		if err != nil {
			return object.Value{}, err
		}
		h := read(self)
		h.Append(name, v)
		return write(self, h), nil
	})
	m.Define("delete", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		name, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		h := read(self)
		h.Delete(name)
		return write(self, h), nil
	})
	m.Define("key?", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		name, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		return object.Bool(read(self).Has(name)), nil
	})
	m.Define("fetch", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) < 1 || len(a) > 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1..2")
		}
		name, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		if v, ok := read(self).Get(name); ok {
			return utf8String(v), nil
		}
		if len(a) == 2 {
			return a[1], nil
		}
		if !block.IsZero() {
			return ctx.Yield(block, a[0])
		}
		return object.Value{}, ctx.Raise(object.KeyError, "key not found: %s", object.QuoteString(name))
	})
	m.Define("get_fields", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		name, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		fields := read(self).Fields(name)
		if fields == nil {
			return object.Nil, nil
		}
		return stdlib.StringList(fields), nil
	})
	// The each methods yield to a block, and without one return an
	// Enumerator over what they would yield, as Ruby's do.
	eachOf := func(name string, items func(h *headers) [][]object.Value) {
		m.Define(name, 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			h := read(self)
			if block.IsZero() {
				return object.EnumeratorValue(&object.Enumerator{Recv: self, Meth: name, Each: func(ctx object.Context, yield func(object.Value) error) error {
					for _, item := range items(h) {
						v := object.NewList(item...)
						if len(item) == 1 {
							v = item[0]
						}
						if err := yield(v); err != nil {
							return err
						}
					}
					return nil
				}}), nil
			}
			for _, item := range items(h) {
				if _, err := ctx.Yield(block, item...); err != nil {
					return object.Value{}, err
				}
			}
			return self, nil
		})
	}
	pairs := func(h *headers) [][]object.Value {
		var out [][]object.Value
		for _, n := range h.names {
			v, _ := h.Get(n)
			out = append(out, []object.Value{utf8String(n), utf8String(v)})
		}
		return out
	}
	eachOf("each_header", pairs)
	eachOf("each", pairs)
	capitalized := func(h *headers) [][]object.Value {
		var out [][]object.Value
		for _, n := range h.names {
			v, _ := h.Get(n)
			out = append(out, []object.Value{utf8String(capitalize(n)), utf8String(v)})
		}
		return out
	}
	eachOf("each_capitalized", capitalized)
	eachOf("canonical_each", capitalized)
	names := func(h *headers) [][]object.Value {
		var out [][]object.Value
		for _, n := range h.names {
			out = append(out, []object.Value{utf8String(n)})
		}
		return out
	}
	eachOf("each_name", names)
	eachOf("each_capitalized_name", func(h *headers) [][]object.Value {
		var out [][]object.Value
		for _, n := range h.names {
			out = append(out, []object.Value{utf8String(capitalize(n))})
		}
		return out
	})
	eachOf("each_key", names)
	eachOf("each_value", func(h *headers) [][]object.Value {
		var out [][]object.Value
		for _, n := range h.names {
			v, _ := h.Get(n)
			out = append(out, []object.Value{utf8String(v)})
		}
		return out
	})
	m.Define("to_hash", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		h := read(self)
		b := object.NewMapBuilder()
		for _, n := range h.names {
			b.Set(utf8String(n), stdlib.StringList(h.Fields(n)))
		}
		return object.MapValue(b.Map()), nil
	})
	m.Define("length", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.Int(int64(len(read(self).names))), nil
	})
	m.Define("size", 0, m.Methods["length"].Native)
	m.Define("content_type", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		main, sub, _ := contentType(read(self))
		if main == "" {
			return object.Nil, nil
		}
		return utf8String(main + "/" + sub), nil
	})
	m.Define("main_type", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		main, _, _ := contentType(read(self))
		if main == "" {
			return object.Nil, nil
		}
		return utf8String(main), nil
	})
	m.Define("sub_type", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		main, sub, _ := contentType(read(self))
		if main == "" {
			return object.Nil, nil
		}
		return utf8String(sub), nil
	})
	m.Define("type_params", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		_, _, params := contentType(read(self))
		b := object.NewMapBuilder()
		keys := make([]string, 0, len(params))
		for k := range params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.Set(utf8String(k), utf8String(params[k]))
		}
		return object.MapValue(b.Map()), nil
	})
	m.Define("charset", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		_, _, params := contentType(read(self))
		if c, ok := params["charset"]; ok {
			return utf8String(c), nil
		}
		return object.Nil, nil
	})
	m.Define("content_length", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		v, ok := read(self).Get("content-length")
		if !ok {
			return object.Nil, nil
		}
		digits := strings.TrimSpace(v)
		if !allDigits(digits) {
			return object.Value{}, ctx.Raise(httpHeaderSyntax, "wrong Content-Length format")
		}
		n, _ := strconv.ParseInt(digits, 10, 64)
		return object.Int(n), nil
	})
	m.Define("chunked?", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		v, ok := read(self).Get("transfer-encoding")
		return object.Bool(ok && strings.Contains(strings.ToLower(v), "chunked")), nil
	})
	m.Define("content_type=", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		s, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		h := read(self)
		h.Set("content-type", s)
		return write(self, h), nil
	})
	m.Define("set_content_type", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) < 1 || len(a) > 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1..2")
		}
		s, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		if len(a) == 2 {
			m, ok := a[1].AsMap()
			if !ok {
				return object.Value{}, ctx.Raise(object.TypeError, "no implicit conversion of %s into Hash", stdlib.KindName(a[1]))
			}
			for i, k := range m.Keys() {
				ks, err := ctx.ToS(k)
				if err != nil {
					return object.Value{}, err
				}
				vs, err := ctx.ToS(m.Values()[i])
				if err != nil {
					return object.Value{}, err
				}
				s += "; " + ks + "=" + vs
			}
		}
		h := read(self)
		h.Set("content-type", s)
		return write(self, h), nil
	})
	m.Define("content_length=", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		h := read(self)
		if a[0].IsNil() {
			h.Delete("content-length")
		} else {
			n, err := stdlib.WantInt(ctx, a[0], "")
			if err != nil {
				return object.Value{}, err
			}
			h.Set("content-length", strconv.FormatInt(n, 10))
		}
		return write(self, h), nil
	})
	// range is the Range header's byte ranges, as Ranges; a range to the
	// end ends at -1, as Ruby's.
	m.Define("range", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		v, ok := read(self).Get("range")
		if !ok {
			return object.Nil, nil
		}
		m := byteRanges.FindStringSubmatch(v)
		if m == nil {
			return object.Value{}, ctx.Raise(httpHeaderSyntax, "invalid syntax for byte-ranges-specifier: '%s'", v)
		}
		var out []object.Value
		for _, spec := range strings.Split(m[1], ",") {
			if strings.TrimSpace(spec) == "" {
				continue
			}
			sm := byteRangeSpec.FindStringSubmatch(spec)
			if sm == nil {
				return object.Value{}, ctx.Raise(httpHeaderSyntax, "invalid byte-range-spec: '%s'", spec)
			}
			d1, _ := strconv.ParseInt(sm[1], 10, 64)
			d2, _ := strconv.ParseInt(sm[2], 10, 64)
			switch {
			case sm[1] != "" && sm[2] != "":
				if d1 > d2 {
					return object.Value{}, ctx.Raise(httpHeaderSyntax, "last-byte-pos MUST greater than or equal to first-byte-pos but '%s'", spec)
				}
				out = append(out, object.RangeValue(&object.Range{Lo: object.Int(d1), Hi: object.Int(d2)}))
			case sm[1] != "":
				out = append(out, object.RangeValue(&object.Range{Lo: object.Int(d1), Hi: object.Int(-1)}))
			default:
				out = append(out, object.RangeValue(&object.Range{Lo: object.Int(-d2), Hi: object.Int(-1)}))
			}
		}
		return object.NewList(out...), nil
	})
	// set_range(r, e = nil) and range=: the Range header of a Range, a
	// length (from the start, or from the end when negative), or an
	// offset and a length; nil drops it.
	setRange := func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) < 1 || len(a) > 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1..2")
		}
		h := read(self)
		r := a[0]
		if r.IsNil() {
			h.Delete("range")
			return write(self, h), nil
		}
		var spec string
		if len(a) == 2 && !a[1].IsNil() {
			off, ok1 := r.AsInt()
			n, ok2 := a[1].AsInt()
			if !ok1 || !ok2 {
				return object.Value{}, ctx.Raise(object.TypeError, "Range/Integer is required")
			}
			r = object.RangeValue(&object.Range{Lo: object.Int(off), Hi: object.Int(off + n), Exclusive: true})
		}
		if n, ok := r.AsInt(); ok {
			if n > 0 {
				spec = "0-" + strconv.FormatInt(n-1, 10)
			} else {
				spec = "-" + strconv.FormatInt(-n, 10)
			}
		} else if rg, ok := r.AsRange(); ok {
			first, ok1 := rg.Lo.AsInt()
			last, ok2 := rg.Hi.AsInt()
			if !ok1 || !ok2 {
				return object.Value{}, ctx.Raise(object.TypeError, "Range/Integer is required")
			}
			if rg.Exclusive {
				last--
			}
			if last == -1 {
				if first > 0 {
					spec = strconv.FormatInt(first, 10) + "-"
				} else {
					spec = "-" + strconv.FormatInt(-first, 10)
				}
			} else {
				switch {
				case first < 0:
					return object.Value{}, ctx.Raise(httpHeaderSyntax, "range.first is negative")
				case last < 0:
					return object.Value{}, ctx.Raise(httpHeaderSyntax, "range.last is negative")
				case first > last:
					return object.Value{}, ctx.Raise(httpHeaderSyntax, "must be .first < .last")
				}
				spec = strconv.FormatInt(first, 10) + "-" + strconv.FormatInt(last, 10)
			}
		} else {
			return object.Value{}, ctx.Raise(object.TypeError, "Range/Integer is required")
		}
		h.Set("range", "bytes="+spec)
		return write(self, h), nil
	}
	m.Define("set_range", -1, setRange)
	m.Define("range=", 1, setRange)
	// content_range is the Content-Range's byte range, nil for another
	// unit; range_length its length.
	contentRange := func(ctx object.Context, h *headers) (lo, hi int64, ok bool, err error) {
		v, has := h.Get("content-range")
		if !has {
			return 0, 0, false, nil
		}
		m := contentRangeRE.FindStringSubmatch(v)
		if m == nil {
			return 0, 0, false, ctx.Raise(httpHeaderSyntax, "wrong Content-Range format")
		}
		if m[1] != "bytes" {
			return 0, 0, false, nil
		}
		lo, _ = strconv.ParseInt(m[2], 10, 64)
		hi, _ = strconv.ParseInt(m[3], 10, 64)
		return lo, hi, true, nil
	}
	m.Define("content_range", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		lo, hi, ok, err := contentRange(ctx, read(self))
		if err != nil || !ok {
			return object.Nil, err
		}
		return object.RangeValue(&object.Range{Lo: object.Int(lo), Hi: object.Int(hi)}), nil
	})
	m.Define("range_length", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		lo, hi, ok, err := contentRange(ctx, read(self))
		if err != nil || !ok {
			return object.Nil, err
		}
		return object.Int(hi - lo + 1), nil
	})
	// initialize_http_header(hash) replaces every field with hash's.
	m.Define("initialize_http_header", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		r := &request{headers: newHeaders()}
		if !a[0].IsNil() {
			if err := r.initHeaders(ctx, a[0]); err != nil {
				return object.Value{}, err
			}
		}
		return write(self, r.headers), nil
	})
	m.Define("connection_close?", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		v, _ := read(self).Get("connection")
		return object.Bool(strings.EqualFold(strings.TrimSpace(v), "close")), nil
	})
	m.Define("connection_keep_alive?", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		v, _ := read(self).Get("connection")
		return object.Bool(strings.EqualFold(strings.TrimSpace(v), "keep-alive")), nil
	})
}

// contentType splits a Content-Type header into its type, subtype and
// parameters.
func contentType(h *headers) (main, sub string, params map[string]string) {
	v, ok := h.Get("content-type")
	params = map[string]string{}
	if !ok {
		return "", "", params
	}
	parts := strings.Split(v, ";")
	mt := strings.TrimSpace(parts[0])
	main, sub, found := strings.Cut(mt, "/")
	if !found {
		sub = ""
	}
	for _, p := range parts[1:] {
		k, val, found := strings.Cut(strings.TrimSpace(p), "=")
		if found {
			params[strings.ToLower(k)] = strings.Trim(val, `"`)
		}
	}
	return strings.ToLower(main), strings.ToLower(sub), params
}

func capitalize(name string) string {
	parts := strings.Split(name, "-")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "-")
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// mapField is a map<string, string> field.
func mapField(c *object.Class, name string) *object.Field {
	taken := func(number int64) bool {
		for _, f := range c.Fields {
			if f.Number == number {
				return true
			}
		}
		return false
	}
	return &object.Field{Name: name, Number: protogenNumber(name, taken), Type: &object.FieldType{Kind: "map", Key: "string", Elem: object.ScalarField("string")}, Owner: c}
}

// The longest header name and value initialize_http_header takes, as
// Ruby's Net::HTTPHeader::MAX_KEY_LENGTH and MAX_FIELD_LENGTH.
const (
	maxKeyLength   = 1024
	maxFieldLength = 65536
)

// initHeaders reads the headers a request is made with, as Ruby's
// initialize_http_header does: a name or value too long is an
// ArgumentError, and an Accept-Encoding of the script's own turns
// decode_content off.
func (r *request) initHeaders(ctx object.Context, v object.Value) error {
	m, ok := v.AsMap()
	if !ok {
		return ctx.Raise(object.TypeError, "no implicit conversion of %s into Hash", stdlib.KindName(v))
	}
	for i, k := range m.Keys() {
		name, err := stdlib.WantString(ctx, k)
		if err != nil {
			return err
		}
		if len(name) > maxKeyLength {
			return ctx.Raise(object.ArgumentError, "too long (%d bytes) header: %s...", len(name), object.QuoteString(name[:30]))
		}
		if s, ok := m.Values()[i].AsString(); ok && len(s) > maxFieldLength {
			return ctx.Raise(object.ArgumentError, "header %s has too long field value: %d", name, len(s))
		}
		if strings.EqualFold(name, "accept-encoding") {
			r.decode = false
		}
	}
	return r.headers.Add(ctx, v)
}

var (
	byteRanges     = regexp.MustCompile(`\Abytes=((?:,[ \t]*)*(?:\d+-\d*|-\d+)(?:[ \t]*,(?:[ \t]*\d+-\d*|-\d+)?)*)\z`)
	byteRangeSpec  = regexp.MustCompile(`(\d+)?\s*-\s*(\d+)?`)
	contentRangeRE = regexp.MustCompile(`\A\s*(\w+)\s+(\d+)-(\d+)/(\d+|\*)`)
)

// multipart is a multipart/form-data body of params, as Ruby's
// encode_multipart_form_data writes it, and its boundary: formopt's
// :boundary, or a random one. A field with a filename (its options',
// or its value's to_path) is a file, with its Content-Type; a value that
// answers read is read.
func multipart(ctx object.Context, params object.Value, opt *object.Map) (object.Value, string, error) {
	optValue := func(m *object.Map, name string) (object.Value, bool) {
		if m == nil {
			return object.Value{}, false
		}
		for i, k := range m.Keys() {
			if n, _ := k.AsFieldName(); n == name {
				return m.Values()[i], true
			}
		}
		return object.Value{}, false
	}
	boundary := ""
	if v, ok := optValue(opt, "boundary"); ok && !v.IsNil() {
		boundary = v.Str()
	} else {
		b := make([]byte, 40)
		_, _ = rand.Read(b)
		boundary = base64.RawURLEncoding.EncodeToString(b)
	}
	type field struct {
		key, value object.Value
		opts       *object.Map
	}
	var fields []field
	if m, ok := params.AsMap(); ok {
		for i, k := range m.Keys() {
			fields = append(fields, field{key: k, value: m.Values()[i]})
		}
	} else {
		elems, err := stdlib.ToList(ctx, params)
		if err != nil {
			return object.Value{}, "", err
		}
		for _, e := range elems {
			kv, err := stdlib.ToList(ctx, e)
			if err != nil {
				return object.Value{}, "", err
			}
			f := field{key: object.Nil, value: object.Nil}
			if len(kv) > 0 {
				f.key = kv[0]
			}
			if len(kv) > 1 {
				f.value = kv[1]
			}
			if len(kv) > 2 {
				f.opts, _ = kv[2].AsMap()
			}
			fields = append(fields, f)
		}
	}
	quote := func(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }
	var buf bytes.Buffer
	binary := false
	for _, f := range fields {
		key, err := ctx.ToS(f.key)
		if err != nil {
			return object.Value{}, "", err
		}
		filename := ""
		hasFile := false
		if v, ok := optValue(f.opts, "filename"); ok {
			hasFile = !v.IsNil()
			filename = v.Str()
		} else if ctx.RespondsTo(f.value, "to_path") {
			p, err := ctx.Call(f.value, "to_path")
			if err != nil {
				return object.Value{}, "", err
			}
			hasFile = true
			filename = path.Base(p.Str())
		}
		var data object.Value
		if ctx.RespondsTo(f.value, "read") {
			if data, err = ctx.Call(f.value, "read"); err != nil {
				return object.Value{}, "", err
			}
		} else {
			s, err := ctx.ToS(f.value)
			if err != nil {
				return object.Value{}, "", err
			}
			data = utf8String(s)
			if f.value.Kind() == object.KindBytes {
				data = f.value
			}
		}
		if data.Kind() == object.KindBytes {
			binary = true
		}
		buf.WriteString("--" + boundary + "\r\n")
		if hasFile {
			ctype := "application/octet-stream"
			if v, ok := optValue(f.opts, "content_type"); ok && !v.IsNil() {
				ctype = v.Str()
			}
			buf.WriteString("Content-Disposition: form-data; name=\"" + quote(key) + "\"; filename=\"" + quote(filename) + "\"\r\nContent-Type: " + ctype + "\r\n\r\n")
		} else {
			buf.WriteString("Content-Disposition: form-data; name=\"" + quote(key) + "\"\r\n\r\n")
		}
		buf.WriteString(data.Str())
		buf.WriteString("\r\n")
	}
	buf.WriteString("--" + boundary + "--\r\n")
	if binary || !utf8.Valid(buf.Bytes()) {
		return object.Bytes(buf.Bytes()), boundary, nil
	}
	return utf8String(buf.String()), boundary, nil
}
