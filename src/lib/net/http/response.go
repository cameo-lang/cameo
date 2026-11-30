package http

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/cameo-lang/cameo/src/lib/uri"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/stdlib"
)

// Net::HTTPResponse and its subclasses by status, as Ruby has them: a
// response is an instance of the class of its status code, so `case res
// when Net::HTTPSuccess` works. The fields are the code, the message, the
// HTTP version, the headers, the body (a String; binary when it is not
// UTF-8, and nil where a response has none) and the URI requested.

var (
	responseClass   = object.NewClass("HTTPResponse", object.ObjectClass)
	responseClasses = map[int]*object.Class{}
	// responseRanges are the classes of a range of codes, by first digit.
	responseRanges  = map[int]*object.Class{}
	unknownResponse *object.Class
)

const (
	sCode = iota
	sMessage
	sVersion
	sHeaders
	sBody
	sURI
	sFieldCount
)

var statusClasses = []struct {
	name string
	code int
}{
	{"HTTPContinue", 100}, {"HTTPSwitchProtocol", 101}, {"HTTPProcessing", 102}, {"HTTPEarlyHints", 103},
	{"HTTPOK", 200}, {"HTTPCreated", 201}, {"HTTPAccepted", 202}, {"HTTPNonAuthoritativeInformation", 203}, {"HTTPNoContent", 204},
	{"HTTPResetContent", 205}, {"HTTPPartialContent", 206}, {"HTTPMultiStatus", 207}, {"HTTPAlreadyReported", 208}, {"HTTPIMUsed", 226},
	{"HTTPMultipleChoices", 300}, {"HTTPMovedPermanently", 301}, {"HTTPFound", 302}, {"HTTPSeeOther", 303}, {"HTTPNotModified", 304},
	{"HTTPUseProxy", 305}, {"HTTPTemporaryRedirect", 307}, {"HTTPPermanentRedirect", 308},
	{"HTTPBadRequest", 400}, {"HTTPUnauthorized", 401}, {"HTTPPaymentRequired", 402}, {"HTTPForbidden", 403}, {"HTTPNotFound", 404},
	{"HTTPMethodNotAllowed", 405}, {"HTTPNotAcceptable", 406}, {"HTTPProxyAuthenticationRequired", 407}, {"HTTPRequestTimeout", 408},
	{"HTTPConflict", 409}, {"HTTPGone", 410}, {"HTTPLengthRequired", 411}, {"HTTPPreconditionFailed", 412}, {"HTTPPayloadTooLarge", 413},
	{"HTTPURITooLong", 414}, {"HTTPUnsupportedMediaType", 415}, {"HTTPRangeNotSatisfiable", 416}, {"HTTPExpectationFailed", 417},
	{"HTTPMisdirectedRequest", 421}, {"HTTPUnprocessableEntity", 422}, {"HTTPLocked", 423}, {"HTTPFailedDependency", 424},
	{"HTTPTooEarly", 425}, {"HTTPUpgradeRequired", 426}, {"HTTPPreconditionRequired", 428}, {"HTTPTooManyRequests", 429},
	{"HTTPRequestHeaderFieldsTooLarge", 431}, {"HTTPUnavailableForLegalReasons", 451},
	{"HTTPInternalServerError", 500}, {"HTTPNotImplemented", 501}, {"HTTPBadGateway", 502}, {"HTTPServiceUnavailable", 503},
	{"HTTPGatewayTimeout", 504}, {"HTTPVersionNotSupported", 505}, {"HTTPVariantAlsoNegotiates", 506}, {"HTTPInsufficientStorage", 507},
	{"HTTPLoopDetected", 508}, {"HTTPNotExtended", 510}, {"HTTPNetworkAuthenticationRequired", 511},
}

var rangeClasses = []struct {
	name  string
	digit int
}{
	{"HTTPInformation", 1}, {"HTTPSuccess", 2}, {"HTTPRedirection", 3}, {"HTTPClientError", 4}, {"HTTPServerError", 5},
}

// response is a response as Go reads it.
type response struct {
	cls *object.Class
	// code is the status as a number, codeStr as the response says it,
	// which HTTPResponse.new takes as any String ("2xx").
	code    int
	codeStr string
	message string
	version string
	headers *headers
	body    object.Value // Bytes, or Nil
	uri     string
	// encoding is the encoding the body is read in (bodyString), from the
	// connection's response_body_encoding or body_encoding=; decoded says
	// the body was inflated (decode_content).
	encoding string
	decoded  bool
	// live is the body while it may still be on the wire, nil for a
	// response whose body is its field.
	live *liveBody
}

// responseState is what a response keeps beside its fields.
type responseState struct {
	encoding string
	decoded  bool
	live     *liveBody
}

// withLive gives the response its body, read or to be read; a body that
// was inflated has its length in Content-Length, as Ruby's has.
func (r *response) withLive(l *liveBody) *response {
	r.live = l
	if l != nil && l.read && l.count != nil && r.headers.Has("content-length") {
		r.headers.Set("content-length", strconv.FormatInt(l.count.n, 10))
	}
	return r
}

// bodyOf is a response's body: read from the wire the first time when it
// is still there, Nil for a response without one or one whose body went
// to read_body's block.
func bodyOf(ctx object.Context, v object.Value) (object.Value, error) {
	r := readResponse(v)
	if r.live == nil {
		return r.body, nil
	}
	if r.live.none || r.live.streamed {
		return object.Nil, nil
	}
	data, err := r.live.readAll()
	if err != nil {
		return object.Value{}, raise(ctx, err, conn{}, r.live.timer)
	}
	return bodyString(data, r.encoding), nil
}

func (r *response) value() object.Value {
	fields := make([]object.Value, len(r.cls.Fields))
	if r.codeStr == "" {
		r.codeStr = strconv.Itoa(r.code)
	}
	fields[sCode] = utf8String(r.codeStr)
	fields[sMessage] = utf8String(r.message)
	fields[sVersion] = utf8String(r.version)
	fields[sHeaders] = r.headers.toMap()
	fields[sBody] = r.body
	fields[sURI] = object.Nil
	if r.uri != "" {
		fields[sURI] = utf8String(r.uri)
	}
	inst := &object.Instance{Cls: r.cls, Fields: fields}
	if r.live != nil || r.encoding != "" || r.decoded {
		inst.Message = &responseState{encoding: r.encoding, decoded: r.decoded, live: r.live}
	}
	return object.InstanceValue(inst)
}

func readResponse(v object.Value) *response {
	inst := v.Instance()
	f := inst.Fields
	code, _ := strconv.Atoi(f[sCode].Str())
	r := &response{cls: inst.Cls, code: code, codeStr: f[sCode].Str(), message: f[sMessage].Str(), version: f[sVersion].Str(), headers: headersOf(f[sHeaders]), body: f[sBody]}
	if !f[sURI].IsNil() {
		r.uri = f[sURI].Str()
	}
	if st, ok := inst.Message.(*responseState); ok {
		r.encoding, r.decoded, r.live = st.encoding, st.decoded, st.live
	}
	return r
}

// classForCode is the response class of a status code: its own, its
// range's, or HTTPUnknownResponse.
func classForCode(code int) *object.Class {
	if c, ok := responseClasses[code]; ok {
		return c
	}
	if c, ok := responseRanges[code/100]; ok {
		return c
	}
	return unknownResponse
}

// exceptionFor is the error class a response's value raises: by range,
// as Ruby's EXCEPTION_TYPE has it.
// errorType is a response class's EXCEPTION_TYPE: what value and error!
// raise for a response of it.
func errorType(cls *object.Class) *object.Class {
	for k := cls; k != nil; k = k.Super {
		if v, ok := k.Consts["EXCEPTION_TYPE"]; ok {
			if c, ok := v.AsClass(); ok {
				return c
			}
		}
	}
	return httpError
}

func exceptionFor(code int) *object.Class {
	switch code / 100 {
	case 1:
		return httpError
	case 3:
		return httpRetriableError
	case 4:
		return httpClientExc
	case 5:
		return httpFatalError
	}
	return httpError
}

func installResponses() {
	c := responseClass
	c.Lexical = netModule
	netModule.Consts[c.Name] = object.ClassValue(c)
	declare(c, []struct{ name, typ string }{{"code", "string"}, {"message", "string"}, {"http_version", "string"}})
	c.FieldIndex["headers"] = len(c.Fields)
	c.Fields = append(c.Fields, mapField(c, "headers"))
	declare(c, []struct{ name, typ string }{{"body", "bytes"}, {"uri", "string"}})
	c.Include(headerModule)
	for _, r := range rangeClasses {
		rc := object.NewClass(r.name, c)
		rc.Lexical = netModule
		netModule.Consts[r.name] = object.ClassValue(rc)
		inherit(rc)
		responseRanges[r.digit] = rc
	}
	unknownResponse = object.NewClass("HTTPUnknownResponse", c)
	unknownResponse.Lexical = netModule
	netModule.Consts["HTTPUnknownResponse"] = object.ClassValue(unknownResponse)
	inherit(unknownResponse)
	codeToObj := object.NewMapBuilder()
	for _, s := range statusClasses {
		sc := object.NewClass(s.name, responseRanges[s.code/100])
		sc.Lexical = netModule
		netModule.Consts[s.name] = object.ClassValue(sc)
		inherit(sc)
		sc.Consts["HAS_BODY"] = object.Bool(s.code != 204 && s.code != 304 && s.code/100 != 1)
		responseClasses[s.code] = sc
		codeToObj.Set(utf8String(strconv.Itoa(s.code)), object.ClassValue(sc))
	}
	netModule.Consts["HTTPRequestURITooLong"] = object.ClassValue(responseClasses[414])
	netModule.Consts["HTTPRequestEntityTooLarge"] = object.ClassValue(responseClasses[413])
	netModule.Consts["HTTPRequestedRangeNotSatisfiable"] = object.ClassValue(responseClasses[416])
	netModule.Consts["HTTPMovedTemporarily"] = object.ClassValue(responseClasses[302])
	netModule.Consts["HTTPClientErrorCode"] = object.ClassValue(responseRanges[4])
	netModule.Consts["HTTPServerErrorCode"] = object.ClassValue(responseRanges[5])
	netModule.Consts["HTTPSuccessCode"] = object.ClassValue(responseRanges[2])
	netModule.Consts["HTTPRedirectionCode"] = object.ClassValue(responseRanges[3])
	netModule.Consts["HTTPInformationCode"] = object.ClassValue(responseRanges[1])
	netModule.Consts["HTTPResponseReceiver"] = object.ClassValue(c)
	c.Consts["CODE_TO_OBJ"] = object.MapValue(codeToObj.Map())
	c.Consts["CODE_CLASS_TO_OBJ"] = func() object.Value {
		b := object.NewMapBuilder()
		for _, r := range rangeClasses {
			b.Set(utf8String(strconv.Itoa(r.digit)), object.ClassValue(responseRanges[r.digit]))
		}
		return object.MapValue(b.Map())
	}()
	for digit, rc := range responseRanges {
		rc.Consts["HAS_BODY"] = object.Bool(rc != responseRanges[1])
		rc.Consts["EXCEPTION_TYPE"] = object.ClassValue(exceptionFor(digit * 100))
	}
	c.Consts["EXCEPTION_TYPE"] = object.ClassValue(httpError)
	unknownResponse.Consts["EXCEPTION_TYPE"] = object.ClassValue(httpError)
	unknownResponse.Consts["HAS_BODY"] = object.True
	// new(http_version, code, message): a response with no body yet,
	// which reading_body reads from a socket.
	newResponse := func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) != 3 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "3")
		}
		var parts [3]string
		for i := range parts {
			s, err := stdlib.WantString(ctx, a[i])
			if err != nil {
				return object.Value{}, err
			}
			parts[i] = s
		}
		code, _ := strconv.Atoi(parts[1])
		r := &response{cls: self.Cls(), version: parts[0], code: code, codeStr: parts[1], message: parts[2], headers: newHeaders(), body: object.Nil, live: &liveBody{}}
		return r.value(), nil
	}
	c.DefineSingleton("new", -1, newResponse)
	// read_new(socket): the response a Net::BufferedIO holds, its status
	// line and headers read; reading_body reads its body.
	c.DefineSingleton("read_new", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		b, err := bufferOf(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		line, ok := b.readLine()
		if !ok {
			return object.Value{}, ctx.Raise(object.EOFError, "end of file reached")
		}
		m := statusLine.FindStringSubmatch(line)
		if m == nil {
			return object.Value{}, ctx.Raise(httpBadResponse, "wrong status line: %s", object.QuoteString(line))
		}
		code, _ := strconv.Atoi(m[2])
		r := &response{cls: classForCode(code), version: m[1], code: code, codeStr: m[2], message: m[3], headers: newHeaders(), body: object.Nil, live: &liveBody{}}
		for {
			line, ok := b.readLine()
			if !ok || line == "" {
				break
			}
			name, value, found := strings.Cut(line, ":")
			if !found {
				return object.Value{}, ctx.Raise(httpBadResponse, "wrong header line format")
			}
			r.headers.Append(strings.TrimSpace(name), strings.TrimSpace(value))
		}
		return r.value(), nil
	})
	c.DefineSingleton("body_permitted?", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		v, ok := self.Cls().Consts["HAS_BODY"]
		return object.Bool(!ok || v.Truthy()), nil
	})
	c.DefineSingleton("exception_type", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		for code, rc := range responseRanges {
			if self.Cls().IsA(rc) {
				return object.ClassValue(exceptionFor(code * 100)), nil
			}
		}
		return object.ClassValue(httpError), nil
	})

	reader := func(name string, f func(r *response) object.Value) {
		c.Define(name, 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			return f(readResponse(self)), nil
		})
	}
	reader("code", func(r *response) object.Value { return utf8String(r.codeStr) })
	reader("message", func(r *response) object.Value { return utf8String(r.message) })
	reader("msg", func(r *response) object.Value { return utf8String(r.message) })
	reader("http_version", func(r *response) object.Value { return utf8String(r.version) })
	body := func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return bodyOf(ctx, self)
	}
	c.Define("body", 0, body)
	c.Define("entity", 0, body)
	// read_body(dest = nil) { |chunk| }: with a block, the body in the
	// pieces the network delivers, and only once; with dest, the body
	// appended to it; else the body.
	c.Define("read_body", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) > 1 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "0..1")
		}
		r := readResponse(self)
		twice := func() error {
			return ctx.Raise(object.IOError, "%s#read_body called twice", r.cls.QualifiedName())
		}
		if !block.IsZero() {
			if len(a) == 1 && !a[0].IsNil() {
				return object.Value{}, ctx.Raise(object.ArgumentError, "both arg and block given for HTTP method")
			}
			if r.live == nil || r.live.read && !r.live.none {
				return object.Value{}, twice()
			}
			if r.live.none {
				return object.Nil, nil
			}
			var blockErr error
			err := r.live.each(func(b []byte) error {
				_, blockErr = ctx.Yield(block, bodyString(b, r.encoding))
				return blockErr
			})
			if blockErr != nil {
				return object.Value{}, blockErr
			}
			if err == errReadTwice {
				return object.Value{}, twice()
			}
			if err != nil {
				return object.Value{}, raise(ctx, err, conn{}, r.live.timer)
			}
			return object.Nil, nil
		}
		v, err := bodyOf(ctx, self)
		if err != nil || len(a) == 0 || a[0].IsNil() || v.IsNil() {
			return v, err
		}
		return ctx.Call(a[0], "<<", v)
	})
	c.Define("body=", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		r := readResponse(self)
		r.live, r.body = nil, a[0]
		return r.value(), nil
	})
	// body_encoding is the encoding body_encoding= set, false for none;
	// setting one reads the body in it.
	c.Define("body_encoding", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		r := readResponse(self)
		if r.encoding == "" {
			return object.False, nil
		}
		return utf8String(r.encoding), nil
	})
	c.Define("body_encoding=", 1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		r := readResponse(self)
		v := a[0]
		switch {
		case v.IsNil() || isBool(v, false):
			r.encoding = ""
		case isBool(v, true):
			_, _, params := contentType(r.headers)
			r.encoding, _ = encodingName(params["charset"])
		default:
			name, err := ctx.ToS(v)
			if err != nil {
				return object.Value{}, err
			}
			enc, ok := encodingName(name)
			if !ok {
				return object.Value{}, ctx.Raise(object.ArgumentError, "unsupported encoding: %s (cameo's strings are UTF-8, US-ASCII or ASCII-8BIT)", name)
			}
			r.encoding = enc
		}
		if r.live == nil && !r.body.IsNil() {
			r.body = bodyString([]byte(r.body.Str()), r.encoding)
		}
		return r.value(), nil
	})
	reader("code_type", func(r *response) object.Value { return object.ClassValue(r.cls) })
	reader("decode_content", func(r *response) object.Value { return object.Bool(r.decoded) })
	self := func(ctx object.Context, s object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return s, nil
	}
	c.Define("header", 0, self)
	c.Define("response", 0, self)
	c.Define("read_header", 0, self)
	// reading_body(socket, body_allowed) { }: the body is read from socket
	// while the block runs, and after it when the block did not.
	c.Define("reading_body", 2, func(ctx object.Context, s object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		r := readResponse(s)
		if r.live == nil {
			return object.Value{}, ctx.Raise(object.IOError, "%s#reading_body: the response has no socket", r.cls.QualifiedName())
		}
		b, err := bufferOf(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		permitted := a[1].Truthy()
		if v, ok := r.cls.Consts["HAS_BODY"]; ok && !v.Truthy() {
			permitted = false
		}
		for k := r.cls; k != nil && permitted; k = k.Super {
			if v, ok := k.Consts["HAS_BODY"]; ok {
				permitted = v.Truthy()
				break
			}
		}
		if !permitted {
			r.live.read, r.live.none = true, true
		} else {
			r.live.r = bytes.NewReader(b.body(r.headers))
		}
		if !block.IsZero() {
			if _, err := ctx.Yield(block); err != nil {
				return object.Value{}, err
			}
		}
		return bodyOf(ctx, s)
	})
	reader("uri", func(r *response) object.Value {
		if r.uri == "" {
			return object.Nil
		}
		v, err := uri.Parse(quietContext{}, r.uri)
		if err != nil {
			return object.Nil
		}
		return v
	})
	reader("inspect", func(r *response) object.Value {
		read := r.live == nil || r.live.read
		return utf8String("#<" + r.cls.QualifiedName() + " " + r.codeStr + " " + r.message + " readbody=" + strconv.FormatBool(read) + ">")
	})
	reader("to_ary", func(r *response) object.Value { return object.Nil })
	// value raises unless the response is a success; error! raises always.
	errorFn := func(ctx object.Context, r *response) error {
		exc := &object.Exception{Cls: errorType(r.cls), Message: r.codeStr + " " + object.QuoteString(r.message), Attrs: map[string]object.Value{"response": r.value()}}
		return exc
	}
	c.Define("value", 0, func(ctx object.Context, s object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		r := readResponse(s)
		if r.cls.IsA(responseRanges[2]) {
			return object.Nil, nil
		}
		return object.Value{}, errorFn(ctx, r)
	})
	c.Define("error!", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.Value{}, errorFn(ctx, readResponse(self))
	})
	c.Define("error_type", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.ClassValue(errorType(readResponse(self).cls)), nil
	})
	installHeaderMethods(c, func(v object.Value) *headers {
		return readResponse(v).headers
	}, func(v object.Value, h *headers) object.Value {
		r := readResponse(v)
		r.headers = h
		return r.value()
	})
	_ = stdlib.ArgError
	_ = strings.ToLower
}
