// Package http is Ruby's net/http library, built into cameo: Net::HTTP
// with its class methods, the request classes, Net::HTTPResponse and its
// subclasses by status, and the errors.
//
// It follows net-http 0.6.0, the version Ruby 3.4 ships, in what a script
// calls and what it gets back. A program reaches the network only through
// the *http.Client its Go host gave it (Program.HTTPClient); without one,
// require "net/http" works and every request raises SocketError. A
// request blocks the goroutine that makes it, so a script fans requests
// out with async. Redirects are not followed, as Ruby does not follow
// them. A Net::HTTP, a request and a response are instances with typed
// fields: http.use_ssl = true and req["Accept"] = "x" rebind the variable
// to the changed copy, as every cameo assignment does, and
// req.set_form_data(h) and req.basic_auth(u, p) return the changed copy
// for the script to bind.
package http

import (
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	neturl "net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/cameo-lang/cameo/src/lib/uri"

	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/protogen"
	"github.com/cameo-lang/cameo/src/stdlib"
	"github.com/cameo-lang/cameo/src/str"
)

// netModule and the classes. Net::HTTP's fields are the connection's
// settings; a request's and a response's are in request.go and
// response.go.
var (
	netModule     = object.NewModule("Net")
	protocolClass = object.NewClass("Protocol", object.ObjectClass)
	httpClass     = object.NewClass("HTTP", protocolClass)
	// Timeout and OpenSSL are shared with resolv and digest: whichever
	// library comes first makes them, the others find them.
	timeoutModule = stdlib.Module("Timeout")
	timeoutError  = timeoutErrorClass()
	socketError   = object.NewClass("SocketError", object.StandardError)
	opensslModule = stdlib.Module("OpenSSL")
	sslModule     = object.NewModule("SSL")
	sslError      = object.NewClass("SSLError", object.StandardError)

	protocolError      = object.NewClass("ProtocolError", object.StandardError)
	protoSyntaxError   = object.NewClass("ProtoSyntaxError", protocolError)
	protoFatalError    = object.NewClass("ProtoFatalError", protocolError)
	protoUnknownError  = object.NewClass("ProtoUnknownError", protocolError)
	protoServerError   = object.NewClass("ProtoServerError", protocolError)
	protoAuthError     = object.NewClass("ProtoAuthError", protocolError)
	protoCommandError  = object.NewClass("ProtoCommandError", protocolError)
	protoRetryError    = object.NewClass("ProtoRetriableError", protocolError)
	httpBadResponse    = object.NewClass("HTTPBadResponse", object.StandardError)
	httpHeaderSyntax   = object.NewClass("HTTPHeaderSyntaxError", object.StandardError)
	httpExceptions     = object.NewModule("HTTPExceptions")
	httpError          = object.NewClass("HTTPError", protocolError)
	httpRetriableError = object.NewClass("HTTPRetriableError", protoRetryError)
	httpClientExc      = object.NewClass("HTTPClientException", protoServerError)
	httpFatalError     = object.NewClass("HTTPFatalError", protoFatalError)
	openTimeout        = object.NewClass("OpenTimeout", timeoutError)
	readTimeout        = object.NewClass("ReadTimeout", timeoutError)
	writeTimeout       = object.NewClass("WriteTimeout", timeoutError)
	econnrefused       = object.NewClass("ECONNREFUSED", object.SystemCallError)
	econnreset         = object.NewClass("ECONNRESET", object.SystemCallError)
	ehostunreach       = object.NewClass("EHOSTUNREACH", object.SystemCallError)
	enetunreach        = object.NewClass("ENETUNREACH", object.SystemCallError)
	etimedout          = object.NewClass("ETIMEDOUT", object.SystemCallError)
)

// timeoutErrorClass is Timeout::Error, found when another library defined
// it and made otherwise.
func timeoutErrorClass() *object.Class {
	if v, ok := timeoutModule.Consts["Error"]; ok {
		if c, isClass := v.AsClass(); isClass {
			return c
		}
	}
	c := object.NewClass("Error", object.RuntimeError)
	c.Lexical = timeoutModule
	timeoutModule.Consts["Error"] = object.ClassValue(c)
	return c
}

// The fields of a Net::HTTP.
const (
	hAddress = iota
	hPort
	hUseSSL
	hOpenTimeout
	hReadTimeout
	hWriteTimeout
	hStarted
	hVerifyMode
	hMaxRetries
	hKeepAlive
	hFieldCount
)

var httpFields = [hFieldCount]struct{ name, typ string }{
	{"address", "string"}, {"port", "int"}, {"use_ssl", "bool"}, {"open_timeout", "float"}, {"read_timeout", "float"},
	{"write_timeout", "float"}, {"started", "bool"}, {"verify_mode", "int"}, {"max_retries", "int"}, {"keep_alive_timeout", "float"},
}

// declare gives a class fields of the names and scalar types given.
func declare(c *object.Class, fields []struct{ name, typ string }) {
	taken := func(number int64) bool {
		for _, f := range c.Fields {
			if f.Number == number {
				return true
			}
		}
		return false
	}
	for _, f := range fields {
		field := &object.Field{Name: f.name, Number: protogen.FieldNumber(f.name, taken), Type: object.ScalarField(f.typ), Owner: c}
		c.FieldIndex[f.name] = len(c.Fields)
		c.Fields = append(c.Fields, field)
	}
}

// inherit copies the superclass's fields into c.
func inherit(c *object.Class) {
	for _, f := range c.Super.Fields {
		c.FieldIndex[f.Name] = len(c.Fields)
		c.Fields = append(c.Fields, f)
	}
}

type fn = object.NativeFn

// Consts are the top-level constants require "net/http" defines in the
// program that requires it: Net. No other program sees them, so a script
// whose host allows no network I/O, which cannot require the library,
// has no Net::HTTP to call.
func Consts() map[string]object.Value {
	return map[string]object.Value{"Net": object.ClassValue(netModule)}
}

// Install defines Net::HTTP and its classes. lib.Install calls it once.
func Install() {
	object.ObjectClass.Consts["SocketError"] = object.ClassValue(socketError)
	sslModule.Lexical = opensslModule
	opensslModule.Consts["SSL"] = object.ClassValue(sslModule)
	sslError.Lexical = sslModule
	sslModule.Consts["SSLError"] = object.ClassValue(sslError)
	sslModule.Consts["VERIFY_NONE"] = object.Int(0)
	sslModule.Consts["VERIFY_PEER"] = object.Int(1)
	for _, c := range []*object.Class{econnrefused, econnreset, ehostunreach, enetunreach, etimedout} {
		c.Lexical = object.ErrnoModule
		object.ErrnoModule.Consts[c.Name] = object.ClassValue(c)
	}
	for _, c := range []*object.Class{protocolClass, httpClass, protocolError, protoSyntaxError, protoFatalError, protoUnknownError, protoServerError,
		protoAuthError, protoCommandError, protoRetryError, httpBadResponse, httpHeaderSyntax, httpExceptions, httpError, httpRetriableError,
		httpClientExc, httpFatalError, openTimeout, readTimeout, writeTimeout} {
		c.Lexical = netModule
		netModule.Consts[c.Name] = object.ClassValue(c)
	}
	netModule.Consts["ProtocRetryError"] = object.ClassValue(protoRetryError)
	netModule.Consts["HTTPServerException"] = object.ClassValue(httpClientExc)
	netModule.Consts["HTTPSession"] = object.ClassValue(httpClass)
	for _, c := range []*object.Class{httpError, httpRetriableError, httpClientExc, httpFatalError} {
		c.Include(httpExceptions)
	}
	// An HTTPExceptions error carries the response that raised it.
	httpExceptions.Define("response", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if exc, ok := self.AsException(); ok {
			if r, ok := exc.Attr("response"); ok {
				return r, nil
			}
		}
		return object.Nil, nil
	})
	httpExceptions.Define("data", 0, httpExceptions.Methods["response"].Native)
	// initialize(message, response), as Ruby's HTTPExceptions takes them:
	// a class of the script's that includes the module makes its errors
	// so.
	httpExceptions.Define("initialize", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) > 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "0..2")
		}
		exc, ok := self.AsException()
		if !ok {
			return object.Nil, nil
		}
		if len(a) >= 1 && !a[0].IsNil() {
			msg, err := ctx.ToS(a[0])
			if err != nil {
				return object.Value{}, err
			}
			exc.Message = msg
		}
		if len(a) == 2 {
			if exc.Attrs == nil {
				exc.Attrs = map[string]object.Value{}
			}
			exc.Attrs["response"] = a[1]
		}
		return object.Nil, nil
	})

	h := httpClass
	h.Consts["VERSION"] = utf8String("0.6.0")
	h.Consts["HAVE_ZLIB"] = object.True
	declare(h, httpFields[:])
	installRequests()
	headerModule.Consts["MAX_KEY_LENGTH"] = object.Int(maxKeyLength)
	headerModule.Consts["MAX_FIELD_LENGTH"] = object.Int(maxFieldLength)
	installResponses()
	installHTTP()
	installBufferedIO()
}

// conn is a Net::HTTP as Go reads it.
type conn struct {
	address      string
	port         int64
	useSSL       bool
	openTimeout  float64
	readTimeout  float64
	writeTimeout float64
	started      bool
	verifyMode   *int64
	maxRetries   int64
	keepAlive    float64
	// extra is what a Net::HTTP keeps beside its fields, on the
	// instance's Message: the settings that are not a field's scalar.
	extra connExtra
	// library is the library whose permission a request needs: net/http,
	// or the library that sends through it with Do.
	library string
}

// connExtra are a connection's proxy, TLS and socket settings, and the
// values the script set that cameo keeps but does not apply.
type connExtra struct {
	proxyAddress string
	proxyPort    int64
	proxyUser    string
	proxyPass    string
	proxyFromEnv bool
	noProxy      string

	verifyHostname         *bool
	minVersion, maxVersion uint16
	caFile, caPath         string
	localHost              string
	localPort              int64
	ipaddr                 string
	continueTimeout        float64

	// debug is set_debug_output's IO, the zero Value for none.
	debug object.Value
	// bodyEncoding is response_body_encoding: false, true, or an
	// encoding's name.
	bodyEncoding object.Value
	// kept are the values of the settings a reader gives back as they
	// were set: cert, key, ciphers and the like, by name.
	kept map[string]object.Value
}

// keep returns e with name's kept value v, copying the map so that no
// other connection sees it.
func (e connExtra) keep(name string, v object.Value) connExtra {
	m := make(map[string]object.Value, len(e.kept)+1)
	for k, x := range e.kept {
		m[k] = x
	}
	m[name] = v
	e.kept = m
	return e
}

// kept is the value the script set for name, nil when it set none.
func (c conn) kept(name string) object.Value {
	if v, ok := c.extra.kept[name]; ok {
		return v
	}
	return object.Nil
}

// transportKey names the settings that need a transport of the
// connection's own, "" when the host's does.
func (c conn) transportKey() string {
	var b strings.Builder
	e := c.extra
	if e.proxyAddress != "" {
		fmt.Fprintf(&b, "proxy=%s:%d:%s:%s;", e.proxyAddress, e.proxyPort, e.proxyUser, e.proxyPass)
	}
	if c.verifyMode != nil && *c.verifyMode == 0 {
		b.WriteString("verify=none;")
	}
	if e.verifyHostname != nil && !*e.verifyHostname {
		b.WriteString("verify_hostname=false;")
	}
	if e.minVersion != 0 || e.maxVersion != 0 {
		fmt.Fprintf(&b, "tls=%d-%d;", e.minVersion, e.maxVersion)
	}
	if e.caFile != "" || e.caPath != "" {
		fmt.Fprintf(&b, "ca=%s|%s;", e.caFile, e.caPath)
	}
	if e.localHost != "" || e.localPort != 0 {
		fmt.Fprintf(&b, "local=%s:%d;", e.localHost, e.localPort)
	}
	if e.ipaddr != "" {
		fmt.Fprintf(&b, "ipaddr=%s;", e.ipaddr)
	}
	if e.continueTimeout > 0 {
		fmt.Fprintf(&b, "continue=%g;", e.continueTimeout)
	}
	return b.String()
}

// transportNeeds says, for an error, which settings need a transport.
func (c conn) transportNeeds() string {
	var needs []string
	e := c.extra
	if e.proxyAddress != "" {
		needs = append(needs, "a proxy")
	}
	if c.verifyMode != nil && *c.verifyMode == 0 || e.verifyHostname != nil && !*e.verifyHostname || e.minVersion != 0 || e.maxVersion != 0 || e.caFile != "" || e.caPath != "" {
		needs = append(needs, "TLS settings")
	}
	if e.localHost != "" || e.localPort != 0 || e.ipaddr != "" {
		needs = append(needs, "a local or fixed address")
	}
	if e.continueTimeout > 0 {
		needs = append(needs, "a continue_timeout")
	}
	return strings.Join(needs, ", ")
}

// debugWriter writes to set_debug_output's IO through its <<, nil when
// the connection has none.
func (c conn) debugWriter(ctx object.Context) func(string) {
	io := c.extra.debug
	if io.IsZero() || io.IsNil() {
		return nil
	}
	method := "<<"
	if !ctx.RespondsTo(io, "<<") {
		method = "write"
	}
	return func(s string) { _, _ = ctx.Call(io, method, utf8String(s)) }
}

// bodyEncodingFor is the encoding a response's body is read in, by
// response_body_encoding: "" for cameo's default, UTF-8 when the body is
// and binary when not; else UTF-8, US-ASCII or ASCII-8BIT, with true
// taking it from the Content-Type's charset.
func (c conn) bodyEncodingFor(h *headers) string {
	v := c.extra.bodyEncoding
	if v.IsZero() || v.IsNil() || isBool(v, false) {
		return ""
	}
	if isBool(v, true) {
		_, _, params := contentType(h)
		name, _ := encodingName(params["charset"])
		return name
	}
	name, _ := encodingName(v.Str())
	return name
}

// encodingName is the encoding cameo reads a body in for a name, and
// false for one cameo has no strings of: cameo's are UTF-8, US-ASCII or
// binary.
func encodingName(name string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "UTF-8", "UTF8":
		return "UTF-8", true
	case "US-ASCII", "ASCII", "ANSI_X3.4-1968", "646":
		return "US-ASCII", true
	case "ASCII-8BIT", "BINARY":
		return "ASCII-8BIT", true
	case "":
		return "", true
	}
	return "", false
}

// proxyClasses are the classes Net::HTTP.Proxy made, with the proxy each
// connection of theirs goes through.
var (
	proxyMu      sync.Mutex
	proxyClasses = map[*object.Class]connExtra{}
)

func readConn(v object.Value) conn {
	f := v.Instance().Fields
	num := func(i int) int64 { n, _ := f[i].AsInt(); return n }
	flt := func(i int) float64 { x, _ := f[i].AsNumber(); return x }
	c := conn{address: f[hAddress].Str(), port: num(hPort), openTimeout: flt(hOpenTimeout), readTimeout: flt(hReadTimeout), writeTimeout: flt(hWriteTimeout), maxRetries: num(hMaxRetries), keepAlive: flt(hKeepAlive)}
	c.useSSL, _ = f[hUseSSL].AsBool()
	c.started, _ = f[hStarted].AsBool()
	if n, ok := f[hVerifyMode].AsInt(); ok {
		c.verifyMode = &n
	}
	if e, ok := v.Instance().Message.(*connExtra); ok {
		c.extra = *e
	}
	return c
}

func buildConn(cls *object.Class, c conn) object.Value {
	fields := make([]object.Value, len(cls.Fields))
	fields[hAddress] = utf8String(c.address)
	fields[hPort] = object.Int(c.port)
	fields[hUseSSL] = object.Bool(c.useSSL)
	fields[hOpenTimeout] = object.Float(c.openTimeout)
	fields[hReadTimeout] = object.Float(c.readTimeout)
	fields[hWriteTimeout] = object.Float(c.writeTimeout)
	fields[hStarted] = object.Bool(c.started)
	fields[hVerifyMode] = object.Nil
	if c.verifyMode != nil {
		fields[hVerifyMode] = object.Int(*c.verifyMode)
	}
	fields[hMaxRetries] = object.Int(c.maxRetries)
	fields[hKeepAlive] = object.Float(c.keepAlive)
	e := c.extra
	return object.InstanceValue(&object.Instance{Cls: cls, Fields: fields, Message: &e})
}

// newConn is Net::HTTP.new(address, port = nil): port nil is 80, and the
// timeouts are Ruby's defaults.
func newConn(address string, port *int64, useSSL bool) conn {
	c := conn{address: address, port: 80, useSSL: useSSL, openTimeout: 60, readTimeout: 60, writeTimeout: 60, maxRetries: 1, keepAlive: 2}
	if useSSL {
		c.port = 443
	}
	if port != nil {
		c.port = *port
	}
	return c
}

// seconds is a Ruby Rational or Integer as cameo gives it: an Integer
// when whole, a Float otherwise.
func seconds(f float64) object.Value {
	if f == float64(int64(f)) {
		return object.Int(int64(f))
	}
	return object.Float(f)
}

// addressArgs reads Net::HTTP.get's and get_response's arguments: a URI
// with a Hash of headers, or a host, a path and a port.
func addressArgs(ctx object.Context, a []object.Value) (c conn, path string, u *uri.Components, hdrs object.Value, err error) {
	hdrs = object.Nil
	if len(a) == 0 || len(a) > 3 {
		return c, "", nil, hdrs, stdlib.ArgError(ctx, len(a), "1..3")
	}
	if len(a) == 1 || a[1].IsNil() || isMap(a[1]) {
		if len(a) == 3 {
			return c, "", nil, hdrs, stdlib.ArgError(ctx, len(a), "1..2")
		}
		uc, ok := uriOf(a[0])
		if !ok {
			if _, isStr := a[0].AsString(); isStr {
				return c, "", nil, hdrs, ctx.Raise(object.ArgumentError, "bad argument (expected URI object or URI string)")
			}
			return c, "", nil, hdrs, ctx.Raise(object.TypeError, "no implicit conversion of %s into String", stdlib.KindName(a[0]))
		}
		if len(a) == 2 {
			hdrs = a[1]
		}
		return connOf(uc), uc.RequestURI, uc, hdrs, nil
	}
	host, err := stdlib.WantString(ctx, a[0])
	if err != nil {
		return c, "", nil, hdrs, err
	}
	if path, err = stdlib.WantString(ctx, a[1]); err != nil {
		return c, "", nil, hdrs, err
	}
	var port *int64
	if len(a) == 3 && !a[2].IsNil() {
		n, err := stdlib.WantInt(ctx, a[2], "")
		if err != nil {
			return c, "", nil, hdrs, err
		}
		port = &n
	}
	return newConn(host, port, false), path, nil, hdrs, nil
}

func isMap(v object.Value) bool { _, ok := v.AsMap(); return ok }

// isBool says whether v is the boolean b.
func isBool(v object.Value, b bool) bool { x, ok := v.AsBool(); return ok && x == b }

// optString is an optional String argument, "" for nil.
func optString(ctx object.Context, a []object.Value, i int) (string, error) {
	if len(a) <= i || a[i].IsNil() {
		return "", nil
	}
	return stdlib.WantString(ctx, a[i])
}

// optInt is an optional Integer argument, 0 for nil.
func optInt(ctx object.Context, a []object.Value, i int) (int64, error) {
	if len(a) <= i || a[i].IsNil() {
		return 0, nil
	}
	return stdlib.WantInt(ctx, a[i], "")
}

// proxyArgs reads p_addr, p_port, p_user, p_pass and p_no_proxy from a at
// i: p_addr :ENV, the default, leaves the proxy to the environment, which
// is the host's client's business; nil goes without; a String names the
// proxy. A class Net::HTTP.Proxy made gives its proxy unless p_addr names
// another.
func proxyArgs(ctx object.Context, cls *object.Class, e connExtra, a []object.Value, i int) (connExtra, error) {
	proxyMu.Lock()
	def, isProxyClass := proxyClasses[cls]
	proxyMu.Unlock()
	if isProxyClass {
		e.proxyAddress, e.proxyPort, e.proxyUser, e.proxyPass = def.proxyAddress, def.proxyPort, def.proxyUser, def.proxyPass
	}
	if len(a) <= i {
		e.proxyFromEnv = !isProxyClass
		return e, nil
	}
	if sym, ok := a[i].AsSymbol(); ok && sym == "ENV" {
		e.proxyFromEnv = !isProxyClass
		return e, nil
	}
	if a[i].IsNil() {
		e.proxyAddress, e.proxyPort, e.proxyUser, e.proxyPass = "", 0, "", ""
		return e, nil
	}
	addr, err := stdlib.WantString(ctx, a[i])
	if err != nil {
		return e, err
	}
	port, err := optInt(ctx, a, i+1)
	if err != nil {
		return e, err
	}
	if port == 0 {
		port = 80
	}
	user, err := optString(ctx, a, i+2)
	if err != nil {
		return e, err
	}
	pass, err := optString(ctx, a, i+3)
	if err != nil {
		return e, err
	}
	noProxy, err := optString(ctx, a, i+4)
	if err != nil {
		return e, err
	}
	e.proxyAddress, e.proxyPort, e.proxyUser, e.proxyPass, e.noProxy = addr, port, user, pass, noProxy
	if noProxy != "" && bypasses(noProxy, "") {
		e.proxyAddress = ""
	}
	return e, nil
}

// bypasses says whether no_proxy, a comma-separated list of hosts and
// domains, names host.
func bypasses(noProxy, host string) bool {
	for _, p := range strings.Split(noProxy, ",") {
		p = strings.TrimSpace(strings.ToLower(p))
		if p == "*" {
			return true
		}
		if p != "" && host != "" && (host == strings.TrimPrefix(p, ".") || strings.HasSuffix(host, "."+strings.TrimPrefix(p, "."))) {
			return true
		}
	}
	return false
}

// tlsVersion reads min_version= and kin: a Symbol such as :TLS1_2, a
// String such as "TLSv1_2", or OpenSSL::SSL::TLS1_2_VERSION.
func tlsVersion(ctx object.Context, v object.Value) (uint16, error) {
	if n, ok := v.AsInt(); ok {
		switch n {
		case tls.VersionTLS10, tls.VersionTLS11, tls.VersionTLS12, tls.VersionTLS13:
			return uint16(n), nil
		}
		return 0, ctx.Raise(object.ArgumentError, "unknown SSL method `%d'", n)
	}
	name := v.Str()
	if sym, ok := v.AsSymbol(); ok {
		name = sym
	}
	switch strings.ToUpper(strings.NewReplacer("v", "", "V", "", ".", "_").Replace(name)) {
	case "TLS1", "TLS1_0":
		return tls.VersionTLS10, nil
	case "TLS1_1":
		return tls.VersionTLS11, nil
	case "TLS1_2":
		return tls.VersionTLS12, nil
	case "TLS1_3":
		return tls.VersionTLS13, nil
	}
	return 0, ctx.Raise(object.ArgumentError, "unknown SSL method `%s'", name)
}

// installHTTP defines Net::HTTP's class methods and the connection object.
func installHTTP() {
	h := httpClass
	sslModule.Consts["TLS1_VERSION"] = object.Int(tls.VersionTLS10)
	sslModule.Consts["TLS1_1_VERSION"] = object.Int(tls.VersionTLS11)
	sslModule.Consts["TLS1_2_VERSION"] = object.Int(tls.VersionTLS12)
	sslModule.Consts["TLS1_3_VERSION"] = object.Int(tls.VersionTLS13)
	if _, ok := sslModule.Consts["VERIFY_PEER"]; !ok {
		sslModule.Consts["VERIFY_PEER"] = object.Int(1)
	}
	if _, ok := sslModule.Consts["VERIFY_NONE"]; !ok {
		sslModule.Consts["VERIFY_NONE"] = object.Int(0)
	}

	// new(address, port = nil, p_addr = :ENV, p_port = nil, p_user = nil,
	// p_pass = nil, p_no_proxy = nil).
	h.DefineSingleton("new", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) < 1 || len(a) > 7 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1..7")
		}
		address, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		var port *int64
		if len(a) >= 2 && !a[1].IsNil() {
			n, err := stdlib.WantInt(ctx, a[1], "")
			if err != nil {
				return object.Value{}, err
			}
			port = &n
		}
		c := newConn(address, port, false)
		if c.extra, err = proxyArgs(ctx, self.Cls(), c.extra, a, 2); err != nil {
			return object.Value{}, err
		}
		if c.extra.noProxy != "" && bypasses(c.extra.noProxy, address) {
			c.extra.proxyAddress = ""
		}
		return buildConn(self.Cls(), c), nil
	})
	h.DefineSingleton("newobj", -1, h.SingletonMethods["new"].Native)
	// start(address, port = nil, p_addr = :ENV, p_port = nil, p_user = nil,
	// p_pass = nil, opt = {}) { |http| }.
	h.DefineSingleton("start", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) < 1 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1+")
		}
		// An options Hash ends the arguments, as Ruby takes it.
		if m, ok := a[len(a)-1].AsMap(); ok && len(a) > 1 {
			kw, a = m, a[:len(a)-1]
		}
		address, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		var port *int64
		if len(a) >= 2 && !a[1].IsNil() {
			n, err := stdlib.WantInt(ctx, a[1], "")
			if err != nil {
				return object.Value{}, err
			}
			port = &n
		}
		c := newConn(address, port, false)
		if c.extra, err = proxyArgs(ctx, self.Cls(), c.extra, a, 2); err != nil {
			return object.Value{}, err
		}
		if c, err = applyOptions(ctx, c, kw); err != nil {
			return object.Value{}, err
		}
		if port == nil && c.useSSL {
			c.port = 443
		}
		return startConn(ctx, self.Cls(), c, block)
	})
	// Proxy(p_addr, p_port = nil, p_user = nil, p_pass = nil, p_use_ssl =
	// nil): a class whose connections go through the proxy; Net::HTTP
	// itself for p_addr nil.
	h.DefineSingleton("Proxy", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) > 5 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "0..5")
		}
		if len(a) == 0 || a[0].IsNil() {
			return self, nil
		}
		e, err := proxyArgs(ctx, nil, connExtra{}, a, 0)
		if err != nil {
			return object.Value{}, err
		}
		pc := object.NewClass("", self.Cls())
		inherit(pc)
		proxyMu.Lock()
		proxyClasses[pc] = e
		proxyMu.Unlock()
		return object.ClassValue(pc), nil
	})
	classProxy := func(name string, f func(e connExtra, ok bool) object.Value) {
		h.DefineSingleton(name, 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			proxyMu.Lock()
			e, ok := proxyClasses[self.Cls()]
			proxyMu.Unlock()
			return f(e, ok), nil
		})
	}
	classProxy("proxy_class?", func(e connExtra, ok bool) object.Value { return object.Bool(ok) })
	classProxy("proxy_address", func(e connExtra, ok bool) object.Value { return optStr(e.proxyAddress) })
	classProxy("proxy_port", func(e connExtra, ok bool) object.Value {
		if !ok {
			return object.Nil
		}
		return object.Int(e.proxyPort)
	})
	classProxy("proxy_user", func(e connExtra, ok bool) object.Value { return optStr(e.proxyUser) })
	classProxy("proxy_pass", func(e connExtra, ok bool) object.Value { return optStr(e.proxyPass) })

	// get(uri, headers = nil) and get(host, path, port = nil): the body.
	h.DefineSingleton("get", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		res, err := classGet(ctx, self.Cls(), withKeywords(a, kw), object.Value{})
		if err != nil {
			return object.Value{}, err
		}
		return bodyOf(ctx, res)
	})
	// get_response(...) { |res| }: the response; the block sees it before
	// its body is read.
	h.DefineSingleton("get_response", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return classGet(ctx, self.Cls(), withKeywords(a, kw), block)
	})
	// get_print(...): the body to $stdout, as it comes.
	h.DefineSingleton("get_print", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		c, path, u, hdrs, err := addressArgs(ctx, withKeywords(a, kw))
		if err != nil {
			return object.Value{}, err
		}
		req, err := buildRequest(ctx, "GET", path, u, hdrs, c)
		if err != nil {
			return object.Value{}, err
		}
		c.extra, _ = proxyArgs(ctx, self.Cls(), c.extra, nil, 0)
		write := ctx.Block(func(args []object.Value) (object.Value, error) {
			return object.Nil, ctx.Write(false, args[0].Str())
		})
		if _, err := performSegments(ctx, c, req, write); err != nil {
			return object.Value{}, err
		}
		return object.Nil, nil
	})
	// post(url, data, header = nil) and put(url, data, header = nil).
	entity := func(name, method string) {
		h.DefineSingleton(name, -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			a = withKeywords(a, kw)
			if len(a) < 2 || len(a) > 3 {
				return object.Value{}, stdlib.ArgError(ctx, len(a), "2..3")
			}
			u, ok := uriOf(a[0])
			if !ok {
				return object.Value{}, ctx.Raise(object.ArgumentError, "bad argument (expected URI object or URI string)")
			}
			c := connOf(u)
			c.extra, _ = proxyArgs(ctx, self.Cls(), c.extra, nil, 0)
			hdrs := object.Nil
			if len(a) == 3 {
				hdrs = a[2]
			}
			req, err := buildRequest(ctx, method, u.RequestURI, u, hdrs, c)
			if err != nil {
				return object.Value{}, err
			}
			if err := setBody(ctx, req, a[1]); err != nil {
				return object.Value{}, err
			}
			return perform(ctx, c, req)
		})
	}
	entity("post", "POST")
	entity("put", "PUT")
	// post_form(url, params): the form, with the URL's user and password
	// as Basic authorization.
	h.DefineSingleton("post_form", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		a = withKeywords(a, kw)
		if len(a) != 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "2")
		}
		u, ok := uriOf(a[0])
		if !ok {
			return object.Value{}, ctx.Raise(object.ArgumentError, "bad argument (expected URI object or URI string)")
		}
		c := connOf(u)
		c.extra, _ = proxyArgs(ctx, self.Cls(), c.extra, nil, 0)
		req, err := buildRequest(ctx, "POST", u.RequestURI, u, object.Nil, c)
		if err != nil {
			return object.Value{}, err
		}
		body, err := formData(ctx, a[1], "&")
		if err != nil {
			return object.Value{}, err
		}
		req.body = utf8String(body)
		req.headers.Set("content-type", "application/x-www-form-urlencoded")
		if u.Userinfo != "" {
			user, pass, _ := strings.Cut(u.Userinfo, ":")
			req.headers.Set("authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(unescape(user)+":"+unescape(pass))))
		}
		return perform(ctx, c, req)
	})
	for name, v := range map[string]object.Value{"version_1_2": object.True, "version_1_2?": object.True, "is_version_1_2?": object.True, "version_1_1?": object.False, "is_version_1_1?": object.False, "default_port": object.Int(80), "http_default_port": object.Int(80), "https_default_port": object.Int(443)} {
		v := v
		h.DefineSingleton(name, 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			return v, nil
		})
	}

	// The connection's readers and setters.
	reader := func(name string, f func(c conn) object.Value) {
		h.Define(name, 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			return f(readConn(self)), nil
		})
	}
	reader("address", func(c conn) object.Value { return utf8String(c.address) })
	reader("port", func(c conn) object.Value { return object.Int(c.port) })
	reader("use_ssl?", func(c conn) object.Value { return object.Bool(c.useSSL) })
	reader("open_timeout", func(c conn) object.Value { return seconds(c.openTimeout) })
	reader("read_timeout", func(c conn) object.Value { return seconds(c.readTimeout) })
	reader("write_timeout", func(c conn) object.Value { return seconds(c.writeTimeout) })
	reader("keep_alive_timeout", func(c conn) object.Value { return seconds(c.keepAlive) })
	reader("continue_timeout", func(c conn) object.Value {
		if c.extra.continueTimeout == 0 {
			return object.Nil
		}
		return seconds(c.extra.continueTimeout)
	})
	reader("max_retries", func(c conn) object.Value { return object.Int(c.maxRetries) })
	reader("started?", func(c conn) object.Value { return object.Bool(c.started) })
	reader("active?", func(c conn) object.Value { return object.Bool(c.started) })
	reader("proxy?", func(c conn) object.Value { return object.Bool(c.extra.proxyAddress != "") })
	reader("proxy_from_env?", func(c conn) object.Value { return object.Bool(c.extra.proxyFromEnv) })
	reader("proxy_address", func(c conn) object.Value { return optStr(c.extra.proxyAddress) })
	reader("proxyaddr", func(c conn) object.Value { return optStr(c.extra.proxyAddress) })
	proxyPort := func(c conn) object.Value {
		if c.extra.proxyAddress == "" {
			return object.Nil
		}
		return object.Int(c.extra.proxyPort)
	}
	reader("proxy_port", proxyPort)
	reader("proxyport", proxyPort)
	reader("proxy_user", func(c conn) object.Value { return optStr(c.extra.proxyUser) })
	reader("proxy_pass", func(c conn) object.Value { return optStr(c.extra.proxyPass) })
	h.Define("proxy_uri", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		c := readConn(self)
		if c.extra.proxyAddress == "" {
			return object.Nil, nil
		}
		return uri.Parse(ctx, "http://"+net.JoinHostPort(c.extra.proxyAddress, strconv.FormatInt(c.extra.proxyPort, 10)))
	})
	reader("verify_mode", func(c conn) object.Value {
		if c.verifyMode == nil {
			return object.Nil
		}
		return object.Int(*c.verifyMode)
	})
	reader("verify_hostname", func(c conn) object.Value {
		if c.extra.verifyHostname == nil {
			return object.Nil
		}
		return object.Bool(*c.extra.verifyHostname)
	})
	reader("ca_file", func(c conn) object.Value { return optStr(c.extra.caFile) })
	reader("ca_path", func(c conn) object.Value { return optStr(c.extra.caPath) })
	reader("local_host", func(c conn) object.Value { return optStr(c.extra.localHost) })
	reader("local_port", func(c conn) object.Value {
		if c.extra.localPort == 0 {
			return object.Nil
		}
		return object.Int(c.extra.localPort)
	})
	reader("ipaddr", func(c conn) object.Value { return optStr(c.extra.ipaddr) })
	reader("response_body_encoding", func(c conn) object.Value {
		if c.extra.bodyEncoding.IsZero() {
			return object.False
		}
		return c.extra.bodyEncoding
	})
	for _, name := range []string{"cert", "key", "cert_store", "ciphers", "ssl_version", "min_version", "max_version", "ssl_timeout", "verify_callback", "verify_depth", "extra_chain_cert", "ignore_eof", "close_on_empty_response"} {
		name := name
		reader(name, func(c conn) object.Value { return c.kept(name) })
	}
	h.Define("peer_cert", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.Nil, nil
	})
	reader("inspect", func(c conn) object.Value {
		open := "false"
		if c.started {
			open = "true"
		}
		return utf8String("#<Net::HTTP " + c.address + ":" + strconv.FormatInt(c.port, 10) + " open=" + open + ">")
	})
	setter := func(name string, set func(ctx object.Context, c *conn, v object.Value) error) {
		h.Define(name+"=", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			c := readConn(self)
			if err := set(ctx, &c, a[0]); err != nil {
				return object.Value{}, err
			}
			return buildConn(self.Instance().Cls, c), nil
		})
	}
	// use_ssl= leaves the port as it is, as Ruby's does; it cannot change
	// once the session started.
	setter("use_ssl", func(ctx object.Context, c *conn, v object.Value) error {
		if c.started && c.useSSL != v.Truthy() {
			return ctx.Raise(object.IOError, "use_ssl value changed, but session already started")
		}
		c.useSSL = v.Truthy()
		return nil
	})
	timeoutSetter := func(name string, field func(c *conn) *float64) {
		setter(name, func(ctx object.Context, c *conn, v object.Value) error {
			if v.IsNil() {
				*field(c) = 0
				return nil
			}
			f, ok := v.AsNumber()
			if !ok {
				return ctx.Raise(object.TypeError, "no implicit conversion of %s into Integer", stdlib.KindName(v))
			}
			*field(c) = f
			return nil
		})
	}
	timeoutSetter("open_timeout", func(c *conn) *float64 { return &c.openTimeout })
	timeoutSetter("read_timeout", func(c *conn) *float64 { return &c.readTimeout })
	timeoutSetter("write_timeout", func(c *conn) *float64 { return &c.writeTimeout })
	timeoutSetter("keep_alive_timeout", func(c *conn) *float64 { return &c.keepAlive })
	timeoutSetter("continue_timeout", func(c *conn) *float64 { return &c.extra.continueTimeout })
	setter("max_retries", func(ctx object.Context, c *conn, v object.Value) error {
		n, err := stdlib.WantInt(ctx, v, "")
		if err == nil && n < 0 {
			return ctx.Raise(object.ArgumentError, "max_retries should be non-negative integer number")
		}
		c.maxRetries = n
		return err
	})
	// verify_mode OpenSSL::SSL::VERIFY_NONE takes any certificate.
	setter("verify_mode", func(ctx object.Context, c *conn, v object.Value) error {
		if v.IsNil() {
			c.verifyMode = nil
			return nil
		}
		n, err := stdlib.WantInt(ctx, v, "")
		c.verifyMode = &n
		return err
	})
	setter("verify_hostname", func(ctx object.Context, c *conn, v object.Value) error {
		if v.IsNil() {
			c.extra.verifyHostname = nil
			return nil
		}
		b := v.Truthy()
		c.extra.verifyHostname = &b
		return nil
	})
	strSetter := func(name string, field func(c *conn) *string) {
		setter(name, func(ctx object.Context, c *conn, v object.Value) error {
			if v.IsNil() {
				*field(c) = ""
				return nil
			}
			s, err := stdlib.WantString(ctx, v)
			*field(c) = s
			return err
		})
	}
	strSetter("ca_file", func(c *conn) *string { return &c.extra.caFile })
	strSetter("ca_path", func(c *conn) *string { return &c.extra.caPath })
	strSetter("local_host", func(c *conn) *string { return &c.extra.localHost })
	strSetter("proxy_address", func(c *conn) *string { return &c.extra.proxyAddress })
	strSetter("proxy_user", func(c *conn) *string { return &c.extra.proxyUser })
	strSetter("proxy_pass", func(c *conn) *string { return &c.extra.proxyPass })
	setter("ipaddr", func(ctx object.Context, c *conn, v object.Value) error {
		if c.started {
			return ctx.Raise(object.IOError, "ipaddr value changed, but session already started")
		}
		s, err := stdlib.WantString(ctx, v)
		c.extra.ipaddr = s
		return err
	})
	setter("local_port", func(ctx object.Context, c *conn, v object.Value) error {
		n, err := optInt(ctx, []object.Value{v}, 0)
		c.extra.localPort = n
		return err
	})
	setter("proxy_port", func(ctx object.Context, c *conn, v object.Value) error {
		n, err := optInt(ctx, []object.Value{v}, 0)
		c.extra.proxyPort = n
		return err
	})
	setter("proxy_from_env", func(ctx object.Context, c *conn, v object.Value) error {
		c.extra.proxyFromEnv = v.Truthy()
		return nil
	})
	versionSetter := func(name string, set func(c *conn, n uint16)) {
		setter(name, func(ctx object.Context, c *conn, v object.Value) error {
			c.extra = c.extra.keep(name, v)
			if v.IsNil() {
				set(c, 0)
				return nil
			}
			n, err := tlsVersion(ctx, v)
			set(c, n)
			return err
		})
	}
	versionSetter("min_version", func(c *conn, n uint16) { c.extra.minVersion = n })
	versionSetter("max_version", func(c *conn, n uint16) { c.extra.maxVersion = n })
	versionSetter("ssl_version", func(c *conn, n uint16) { c.extra.minVersion, c.extra.maxVersion = n, n })
	setter("response_body_encoding", func(ctx object.Context, c *conn, v object.Value) error {
		if b, ok := v.AsBool(); v.IsNil() || ok && (b || !b) {
			c.extra.bodyEncoding = v
			return nil
		}
		name, err := ctx.ToS(v)
		if err != nil {
			return err
		}
		if _, ok := encodingName(name); !ok {
			return ctx.Raise(object.ArgumentError, "unsupported encoding: %s (cameo's strings are UTF-8, US-ASCII or ASCII-8BIT)", name)
		}
		c.extra.bodyEncoding = utf8String(name)
		return nil
	})
	// Kept as set and given back by the reader; cameo applies none of
	// them: an OpenSSL certificate or key is not something cameo has.
	for _, name := range []string{"cert", "key", "cert_store", "ciphers", "ssl_timeout", "verify_callback", "verify_depth", "extra_chain_cert", "ignore_eof", "close_on_empty_response"} {
		name := name
		setter(name, func(ctx object.Context, c *conn, v object.Value) error {
			c.extra = c.extra.keep(name, v)
			return nil
		})
	}
	// set_debug_output(io): what goes over the connection, written to io
	// with <<, as Ruby's.
	h.Define("set_debug_output", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		c := readConn(self)
		if c.started {
			_ = ctx.Write(true, "Net::HTTP#set_debug_output called after HTTP started\n")
		}
		c.extra.debug = a[0]
		return buildConn(self.Instance().Cls, c), nil
	})
	h.Define("debug_output=", 1, h.Methods["set_debug_output"].Native)

	h.Define("start", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		c := readConn(self)
		if c.started {
			return object.Value{}, ctx.Raise(object.IOError, "HTTP session already opened")
		}
		return startConn(ctx, self.Instance().Cls, c, block)
	})
	h.Define("finish", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		c := readConn(self)
		if !c.started {
			return object.Value{}, ctx.Raise(object.IOError, "HTTP session not yet started")
		}
		c.started = false
		return buildConn(self.Instance().Cls, c), nil
	})

	// request(req, body = nil) { |res| }: the block sees the response
	// before its body is read.
	h.Define("request", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) < 1 || len(a) > 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1..2")
		}
		req, ok := requestOf(a[0])
		if !ok {
			return object.Value{}, ctx.Raise(object.ArgumentError, "expected a Net::HTTPRequest, not %s", stdlib.KindName(a[0]))
		}
		c := readConn(self)
		if !req.headers.Has("host") {
			req.headers.Set("host", hostHeader(c))
		}
		if len(a) == 2 && !a[1].IsNil() {
			if err := setBody(ctx, req, a[1]); err != nil {
				return object.Value{}, err
			}
		}
		return send3(ctx, c, req, block, false)
	})
	// The verbs, with Ruby's arguments: the body for those that send one,
	// then the headers, and the headers a verb sends when given none.
	type verbSpec struct {
		method   string
		data     int // 0 none, 1 required, 2 optional
		defaults map[string]string
		block    int // 0 none, 1 body segments, 2 the response
	}
	verb := func(name string, v verbSpec) {
		h.Define(name, -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			a = withKeywords(a, kw)
			min, max := 1, 2
			switch v.data {
			case 1:
				min, max = 2, 3
			case 2:
				max = 3
			}
			if v.block == 1 {
				max++ // dest
			}
			if len(a) < min || len(a) > max {
				return object.Value{}, stdlib.ArgError(ctx, len(a), strconv.Itoa(min)+".."+strconv.Itoa(max))
			}
			path, err := pathArg(ctx, a[0])
			if err != nil {
				return object.Value{}, err
			}
			c := readConn(self)
			i := 1
			var data object.Value
			if v.data != 0 {
				if len(a) > 1 {
					data = a[1]
				}
				i = 2
			}
			hdrs := object.Nil
			if len(a) > i {
				hdrs = a[i]
			} else if v.defaults != nil {
				b := object.NewMapBuilder()
				for k, x := range v.defaults {
					b.Set(utf8String(k), utf8String(x))
				}
				hdrs = object.MapValue(b.Map())
			}
			req, err := buildRequest(ctx, v.method, path, nil, hdrs, c)
			if err != nil {
				return object.Value{}, err
			}
			if !data.IsZero() && !data.IsNil() {
				if err := setBody(ctx, req, data); err != nil {
					return object.Value{}, err
				}
			}
			var dest object.Value
			if v.block == 1 && len(a) > i+1 {
				dest = a[i+1]
			}
			switch {
			case v.block == 1 && !block.IsZero():
				return send3(ctx, c, req, block, true)
			case v.block == 2 && !block.IsZero():
				return send3(ctx, c, req, block, false)
			}
			res, err := perform(ctx, c, req)
			if err != nil || dest.IsZero() || dest.IsNil() {
				return res, err
			}
			// dest takes the body: a String gets it appended, as Ruby's.
			body, err := bodyOf(ctx, res)
			if err != nil {
				return object.Value{}, err
			}
			if _, err := ctx.Call(dest, "<<", body); err != nil {
				return object.Value{}, err
			}
			return res, nil
		})
	}
	verb("get", verbSpec{method: "GET", block: 1})
	verb("head", verbSpec{method: "HEAD"})
	verb("post", verbSpec{method: "POST", data: 1, block: 1})
	verb("patch", verbSpec{method: "PATCH", data: 1, block: 1})
	verb("put", verbSpec{method: "PUT", data: 1})
	verb("delete", verbSpec{method: "DELETE", defaults: map[string]string{"Depth": "Infinity"}})
	verb("options", verbSpec{method: "OPTIONS"})
	verb("trace", verbSpec{method: "TRACE"})
	verb("move", verbSpec{method: "MOVE"})
	verb("copy", verbSpec{method: "COPY"})
	verb("mkcol", verbSpec{method: "MKCOL", data: 2})
	verb("propfind", verbSpec{method: "PROPFIND", data: 2, defaults: map[string]string{"Depth": "0"}})
	verb("proppatch", verbSpec{method: "PROPPATCH", data: 1})
	verb("lock", verbSpec{method: "LOCK", data: 1})
	verb("unlock", verbSpec{method: "UNLOCK", data: 1})
	for _, n := range []string{"request_get", "get2"} {
		verb(n, verbSpec{method: "GET", block: 2})
	}
	for _, n := range []string{"request_head", "head2"} {
		verb(n, verbSpec{method: "HEAD", block: 2})
	}
	for _, n := range []string{"request_post", "post2"} {
		verb(n, verbSpec{method: "POST", data: 1, block: 2})
	}
	for _, n := range []string{"request_put", "put2"} {
		verb(n, verbSpec{method: "PUT", data: 1, block: 2})
	}
	// send_request(name, path, data = nil, header = nil).
	h.Define("send_request", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		a = withKeywords(a, kw)
		if len(a) < 2 || len(a) > 4 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "2..4")
		}
		method, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		path, err := pathArg(ctx, a[1])
		if err != nil {
			return object.Value{}, err
		}
		c := readConn(self)
		hdrs := object.Nil
		if len(a) == 4 {
			hdrs = a[3]
		}
		req, err := buildRequest(ctx, strings.ToUpper(method), path, nil, hdrs, c)
		if err != nil {
			return object.Value{}, err
		}
		if len(a) >= 3 && !a[2].IsNil() {
			if err := setBody(ctx, req, a[2]); err != nil {
				return object.Value{}, err
			}
		}
		return perform(ctx, c, req)
	})
}

// send3 sends a request whose call has a block: segments gives the block
// the body in pieces, otherwise it sees the response before its body.
func send3(ctx object.Context, c conn, req *request, block object.Value, segments bool) (object.Value, error) {
	if block.IsZero() {
		return perform(ctx, c, req)
	}
	if segments {
		return performSegments(ctx, c, req, block)
	}
	return performYielding(ctx, c, req, block)
}

// pathArg is a verb's path: a String, or a URI, whose request path it is.
func pathArg(ctx object.Context, v object.Value) (string, error) {
	if u, ok := uri.Of(v); ok {
		return u.RequestURI, nil
	}
	return stdlib.WantString(ctx, v)
}

// buildRequest makes the request a call sends: the method's class with
// Ruby's default headers, initheader's, and the connection's Host.
func buildRequest(ctx object.Context, method, path string, u *uri.Components, hdrs object.Value, c conn) (*request, error) {
	cls := requestClasses[method]
	if cls == nil {
		cls = genericRequestClass
	}
	req := newRequest(cls, method, path, u)
	if !req.headers.Has("host") {
		req.headers.Set("host", hostHeader(c))
	}
	if !hdrs.IsZero() && !hdrs.IsNil() {
		if err := req.initHeaders(ctx, hdrs); err != nil {
			return nil, err
		}
	}
	return req, nil
}

// setBody makes v the body of req: a String, or an IO-like object whose
// read gives it, as Ruby's request(req, body) takes either.
func setBody(ctx object.Context, req *request, v object.Value) error {
	if _, ok := v.AsString(); ok {
		req.body, req.stream = v, object.Nil
		return nil
	}
	if ctx.RespondsTo(v, "read") {
		req.body, req.stream = object.Nil, v
		if !req.headers.Has("content-length") && !req.headers.Has("transfer-encoding") {
			req.headers.Set("transfer-encoding", "chunked")
		}
		return nil
	}
	_, err := stdlib.WantString(ctx, v)
	return err
}

// optStr is s, nil when empty.
func optStr(s string) object.Value {
	if s == "" {
		return object.Nil
	}
	return utf8String(s)
}

// unescape is a URI's percent-decoding of s, s itself when it does not
// decode.
func unescape(s string) string {
	if u, err := neturl.PathUnescape(s); err == nil {
		return u
	}
	return s
}

// withKeywords is the arguments with the keywords as a trailing Hash: a
// header Hash a script writes as keywords, "Content-Type" => "text/plain".
func withKeywords(a []object.Value, kw *object.Map) []object.Value {
	if kw == nil || kw.Len() == 0 {
		return a
	}
	return append(append([]object.Value(nil), a...), object.MapValue(kw))
}

// applyOptions reads Net::HTTP.start's keyword options into a connection.
func applyOptions(ctx object.Context, c conn, kw *object.Map) (conn, error) {
	if kw == nil {
		return c, nil
	}
	for i, k := range kw.Keys() {
		name, _ := k.AsFieldName()
		v := kw.Values()[i]
		switch name {
		case "use_ssl":
			c.useSSL = v.Truthy()
		case "open_timeout", "read_timeout", "write_timeout", "keep_alive_timeout":
			f, ok := v.AsNumber()
			if !ok && !v.IsNil() {
				return c, ctx.Raise(object.TypeError, "no implicit conversion of %s into Integer", stdlib.KindName(v))
			}
			switch name {
			case "open_timeout":
				c.openTimeout = f
			case "read_timeout":
				c.readTimeout = f
			case "write_timeout":
				c.writeTimeout = f
			default:
				c.keepAlive = f
			}
		case "verify_mode":
			if !v.IsNil() {
				n, err := stdlib.WantInt(ctx, v, "")
				if err != nil {
					return c, err
				}
				c.verifyMode = &n
			}
		case "max_retries":
			n, err := stdlib.WantInt(ctx, v, "")
			if err != nil {
				return c, err
			}
			c.maxRetries = n
		}
	}
	return c, nil
}

// startConn is Net::HTTP.start and Net::HTTP#start: with a block, the
// started connection goes to the block and its value comes back; without
// one the started connection is returned.
func startConn(ctx object.Context, cls *object.Class, c conn, block object.Value) (object.Value, error) {
	c.started = true
	v := buildConn(cls, c)
	if block.IsZero() {
		return v, nil
	}
	return ctx.Yield(block, v)
}

// classGet is Net::HTTP.get's and get_response's request: with a block,
// the block sees the response before its body is read.
func classGet(ctx object.Context, cls *object.Class, a []object.Value, block object.Value) (object.Value, error) {
	c, path, u, hdrs, err := addressArgs(ctx, a)
	if err != nil {
		return object.Value{}, err
	}
	if c.extra, err = proxyArgs(ctx, cls, c.extra, nil, 0); err != nil {
		return object.Value{}, err
	}
	req, err := buildRequest(ctx, "GET", path, u, hdrs, c)
	if err != nil {
		return object.Value{}, err
	}
	return send3(ctx, c, req, block, false)
}

// hostHeader is the Host header of a connection: the address, with the
// port when it is not the scheme's default.
func hostHeader(c conn) string {
	addr := c.address
	if strings.Contains(addr, ":") {
		addr = "[" + addr + "]" // an IPv6 address, as Ruby's addr_port writes it
	}
	if c.useSSL && c.port == 443 || !c.useSSL && c.port == 80 {
		return addr
	}
	return addr + ":" + strconv.FormatInt(c.port, 10)
}

// utf8String is a UTF-8 String of s.
func utf8String(s string) object.Value { return object.NewString(s, str.UTF8) }
