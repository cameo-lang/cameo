package http

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	gohttp "net/http"
	"net/http/httptrace"
	neturl "net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	cameozlib "github.com/cameo-lang/cameo/src/lib/zlib"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/protogen"
	"github.com/cameo-lang/cameo/src/str"
	"github.com/spf13/afero"
)

// host is what the interpreter gives a request: the client the Go host
// set, and the channel a stopped run closes. eval.Interp implements it.
type host interface {
	HTTPClient() *gohttp.Client
	Done() <-chan struct{}
}

// idempotent are the methods Ruby's Net::HTTP sends again, up to
// max_retries times, when the connection fails under them.
var idempotent = map[string]bool{"GET": true, "HEAD": true, "PUT": true, "DELETE": true, "OPTIONS": true, "TRACE": true}

// liveBody is a response's body while the response is in a block: on the
// wire until a reader asks for it, then kept. Every copy of the response
// shares it, so the body a block read is the body the response returns.
type liveBody struct {
	mu sync.Mutex
	// r reads the body, inflated when the request decodes content.
	r     io.Reader
	close func()
	// data is the body once read; read says it was, streamed that it went
	// to read_body's block in pieces and is not kept.
	data     []byte
	read     bool
	streamed bool
	// none says the response has no body: a HEAD's, a 204's.
	none bool
	// count tells the inflater's byte count to the Content-Length, set
	// once the body is read.
	count *countingReader
	err   error
	// timer is the read timeout, restarted on each piece.
	timer *phaseTimer
	// debug is the set_debug_output's writer, nil for none.
	debug func(string)
}

// readAll reads the rest of the body and keeps it.
func (l *liveBody) readAll() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.read || l.r == nil {
		return l.data, l.err
	}
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	for {
		n, err := l.r.Read(chunk)
		if n > 0 {
			l.timer.restart()
			buf.Write(chunk[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			l.err = err
			break
		}
	}
	l.data, l.read = buf.Bytes(), true
	if l.debug != nil && l.err == nil {
		l.debug(fmt.Sprintf("reading %d bytes...\n-> %s\nread %d bytes\n", len(l.data), object.QuoteString(string(l.data)), len(l.data)))
	}
	l.finish()
	return l.data, l.err
}

// each reads the body in the pieces the network delivers and gives each
// to yield; the body is not kept.
func (l *liveBody) each(yield func([]byte) error) error {
	l.mu.Lock()
	if l.read {
		l.mu.Unlock()
		return errReadTwice
	}
	l.read, l.streamed = true, true
	l.mu.Unlock()
	if l.r == nil {
		return nil
	}
	defer l.finish()
	chunk := make([]byte, 32*1024)
	for {
		n, err := l.r.Read(chunk)
		if n > 0 {
			l.timer.restart()
			if yerr := yield(append([]byte(nil), chunk[:n]...)); yerr != nil {
				return yerr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			l.err = err
			return err
		}
	}
}

// finish closes the body and stops its timer.
func (l *liveBody) finish() {
	if l.close != nil {
		l.close()
		l.close = nil
	}
}

var errReadTwice = errors.New("read twice")

// countingReader counts the bytes read through it: the inflated length
// Ruby puts in Content-Length.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// The phases of a request, each with its own timeout, as Ruby's Net::HTTP
// has them: connecting (open_timeout), writing the request
// (write_timeout), and waiting for the response (read_timeout), which
// starts again with each piece of the body.
const (
	phaseOpen = iota
	phaseWrite
	phaseRead
)

// phaseTimer cancels a request when the phase it is in runs over its
// timeout, and remembers which phase that was.
type phaseTimer struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	timeouts [3]time.Duration
	phase    int
	t        *time.Timer
	fired    int // the phase that ran over, -1 for none
}

func newPhaseTimer(cancel context.CancelFunc, c conn) *phaseTimer {
	d := func(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
	p := &phaseTimer{cancel: cancel, timeouts: [3]time.Duration{d(c.openTimeout), d(c.writeTimeout), d(c.readTimeout)}, fired: -1}
	p.enter(phaseOpen)
	return p
}

// enter starts phase's timeout; a phase without one waits as long as it
// takes.
func (p *phaseTimer) enter(phase int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.t != nil {
		p.t.Stop()
	}
	p.phase = phase
	if p.timeouts[phase] <= 0 {
		p.t = nil
		return
	}
	p.t = time.AfterFunc(p.timeouts[phase], func() {
		p.mu.Lock()
		p.fired = phase
		p.mu.Unlock()
		p.cancel()
	})
}

// restart starts the current phase's timeout again: a piece of the body
// came.
func (p *phaseTimer) restart() {
	if p == nil {
		return
	}
	p.mu.Lock()
	phase := p.phase
	p.mu.Unlock()
	p.enter(phase)
}

func (p *phaseTimer) stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.t != nil {
		p.t.Stop()
	}
}

func (p *phaseTimer) firedPhase() int {
	if p == nil {
		return -1
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fired
}

// perform sends a request and returns the response with its body read.
func perform(ctx object.Context, c conn, req *request) (object.Value, error) {
	res, live, err := send(ctx, c, req)
	if err != nil {
		return object.Value{}, err
	}
	if _, err := live.readAll(); err != nil {
		return object.Value{}, raise(ctx, err, c, live.timer)
	}
	return res.withLive(live).value(), nil
}

// performYielding sends a request and gives the response to block before
// its body is read, so that the block may read it in pieces
// (read_body { |chunk| }); what the block left is read after it.
func performYielding(ctx object.Context, c conn, req *request, block object.Value) (object.Value, error) {
	res, live, err := send(ctx, c, req)
	if err != nil {
		return object.Value{}, err
	}
	defer live.finish()
	v := res.withLive(live).value()
	if _, err := ctx.Yield(block, v); err != nil {
		return object.Value{}, err
	}
	if _, err := live.readAll(); err != nil {
		return object.Value{}, raise(ctx, err, c, live.timer)
	}
	return v, nil
}

// performSegments sends a request and gives its body to block in the
// pieces the network delivers, as get { |segment| } does; the response
// it returns keeps no body.
func performSegments(ctx object.Context, c conn, req *request, block object.Value) (object.Value, error) {
	res, live, err := send(ctx, c, req)
	if err != nil {
		return object.Value{}, err
	}
	// An error of the block's own, a raise or a break, goes up as it is.
	var blockErr error
	err = live.each(func(b []byte) error {
		_, blockErr = ctx.Yield(block, bodyString(b, res.encoding))
		return blockErr
	})
	if blockErr != nil {
		return object.Value{}, blockErr
	}
	if err != nil {
		return object.Value{}, raise(ctx, err, c, live.timer)
	}
	return res.withLive(live).value(), nil
}

// send sends a request and returns the response's head, with its body
// still to read.
func send(ctx object.Context, c conn, req *request) (*response, *liveBody, error) {
	h, isHost := ctx.(host)
	var base *gohttp.Client
	if isHost {
		base = h.HTTPClient()
	}
	where := fmt.Sprintf("%s:%d", c.address, c.port)
	library := c.library
	if library == "" {
		library = "net/http"
	}
	if !ctx.IOAllowed(library) {
		return nil, nil, ctx.Raise(socketError, "Failed to open TCP connection to %s (the host allows no network I/O; run the script with cameo --io=network, or let the program say AllowIO(\"network\") or AllowIO(%q))", where, library)
	}
	if base == nil {
		return nil, nil, ctx.Raise(socketError, "Failed to open TCP connection to %s (the program has no network access: its host gave it no HTTP client)", where)
	}
	client, err := clientFor(ctx, base, c)
	if err != nil {
		return nil, nil, err
	}
	body, hasBody, err := requestBody(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	scheme := "http"
	if c.useSSL {
		scheme = "https"
	}
	url := scheme + "://" + net.JoinHostPort(c.address, strconv.FormatInt(c.port, 10)) + req.path
	debug := c.debugWriter(ctx)
	if debug != nil {
		debug(fmt.Sprintf("opening connection to %s...\nopened\n", where))
	}
	tries := 0
	for {
		res, live, err := sendOnce(ctx, h, isHost, client, c, req, url, body, hasBody, debug)
		if err == nil {
			return res, live, nil
		}
		var exc *object.Exception
		retry := !errors.As(err, &exc) && idempotent[req.method] && int64(tries) < c.maxRetries && retriable(err, live)
		if !retry {
			if errors.As(err, &exc) {
				return nil, nil, err
			}
			var timer *phaseTimer
			if live != nil {
				timer = live.timer
			}
			return nil, nil, raise(ctx, err, c, timer)
		}
		tries++
	}
}

// retriable says whether a failed request may be sent again: a dropped
// connection or a read that ran over, as Ruby retries them; never a
// connection that did not open.
func retriable(err error, live *liveBody) bool {
	if live != nil && live.timer.firedPhase() == phaseOpen {
		return false
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNABORTED) ||
		live != nil && live.timer.firedPhase() == phaseRead
}

// sendOnce makes one attempt at a request. On an error the returned
// liveBody, when not nil, carries only the timer, which says which
// timeout ran over.
func sendOnce(ctx object.Context, h host, isHost bool, client *gohttp.Client, c conn, req *request, url string, body []byte, hasBody bool, debug func(string)) (*response, *liveBody, error) {
	bg, cancel := context.WithCancel(context.Background())
	timer := newPhaseTimer(cancel, c)
	failed := func(err error) (*response, *liveBody, error) {
		timer.stop()
		cancel()
		return nil, &liveBody{timer: timer}, err
	}
	if isHost {
		// A stopped run cancels the request.
		stopped, done := h.Done(), bg.Done()
		go func() {
			select {
			case <-stopped:
				cancel()
			case <-done:
			}
		}()
	}
	bg = httptrace.WithClientTrace(bg, &httptrace.ClientTrace{
		GotConn:      func(httptrace.GotConnInfo) { timer.enter(phaseWrite) },
		WroteRequest: func(httptrace.WroteRequestInfo) { timer.enter(phaseRead) },
	})
	var rd io.Reader
	if hasBody {
		rd = bytes.NewReader(body)
	}
	greq, err := gohttp.NewRequestWithContext(bg, req.method, url, rd)
	if err != nil {
		timer.stop()
		cancel()
		return nil, nil, ctx.Raise(object.ArgumentError, "%v", err)
	}
	for _, name := range req.headers.names {
		value, _ := req.headers.Get(name)
		switch name {
		case "host":
			greq.Host = value
		case "content-length", "transfer-encoding":
			// Go writes these from ContentLength.
		default:
			greq.Header.Set(name, value)
		}
	}
	if hasBody {
		greq.ContentLength = int64(len(body))
		if te, _ := req.headers.Get("transfer-encoding"); strings.EqualFold(te, "chunked") {
			greq.ContentLength = -1
			greq.TransferEncoding = []string{"chunked"}
		}
		// Ruby supplies a form content type for a body sent without one.
		if !req.headers.Has("content-type") {
			greq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if debug != nil {
		var b strings.Builder
		b.WriteString(req.method + " " + req.path + " HTTP/1.1\r\n")
		for _, name := range req.headers.names {
			v, _ := req.headers.Get(name)
			b.WriteString(capitalize(name) + ": " + v + "\r\n")
		}
		b.WriteString("\r\n")
		debug("<- " + object.QuoteString(b.String()) + "\n")
		if hasBody {
			debug("<- " + object.QuoteString(string(body)) + "\n")
		}
	}
	resp, err := client.Do(greq)
	if err != nil {
		return failed(err)
	}
	res := &response{cls: classForCode(resp.StatusCode), code: resp.StatusCode, version: fmt.Sprintf("%d.%d", resp.ProtoMajor, resp.ProtoMinor), headers: newHeaders(), body: object.Nil}
	res.message = strings.TrimPrefix(resp.Status, strconv.Itoa(resp.StatusCode)+" ")
	for _, name := range canonicalOrder(resp.Header) {
		for _, v := range resp.Header.Values(name) {
			res.headers.Append(name, v)
		}
	}
	res.encoding = c.bodyEncodingFor(res.headers)
	if req.uri != nil {
		res.uri = uriString(*req.uri)
	} else {
		res.uri = url
	}
	if debug != nil {
		var b strings.Builder
		b.WriteString("-> " + object.QuoteString(fmt.Sprintf("HTTP/%d.%d %s\r\n", resp.ProtoMajor, resp.ProtoMinor, resp.Status)) + "\n")
		for _, name := range res.headers.names {
			for _, v := range res.headers.Fields(name) {
				b.WriteString("-> " + object.QuoteString(capitalize(name)+": "+v+"\r\n") + "\n")
			}
		}
		b.WriteString("-> \"\\r\\n\"\n")
		debug(b.String())
	}
	live := &liveBody{timer: timer, debug: debug}
	live.close = func() {
		resp.Body.Close()
		timer.stop()
		cancel()
		if debug != nil {
			if resp.Close {
				debug("Conn close\n")
			} else {
				debug("Conn keep-alive\n")
			}
		}
	}
	permitted := req.method != "HEAD" && resp.StatusCode != 204 && resp.StatusCode != 304 && resp.StatusCode/100 != 1
	if !permitted {
		live.read, live.none = true, true
		live.finish()
		return res, live, nil
	}
	timer.enter(phaseRead)
	var r io.Reader = resp.Body
	if req.decode {
		enc, _ := res.headers.Get("content-encoding")
		switch strings.ToLower(strings.TrimSpace(enc)) {
		case "gzip", "x-gzip":
			zr, err := gzip.NewReader(resp.Body)
			if err != nil {
				live.finish()
				return failed(err)
			}
			r = zr
		case "deflate":
			r = inflater(resp.Body)
		case "identity":
		default:
			enc = ""
		}
		if enc != "" {
			res.headers.Delete("content-encoding")
			live.count = &countingReader{r: r}
			r = live.count
			res.decoded = true
		}
	}
	live.r = r
	return res, live, nil
}

// inflater reads a deflate body: zlib-wrapped as the RFC says, or raw
// deflate as some servers send it, the way Ruby's Inflater takes both.
func inflater(r io.Reader) io.Reader {
	var head [2]byte
	br := &peekReader{r: r}
	n, _ := io.ReadFull(br, head[:])
	br.unread(head[:n])
	if n == 2 && head[0]&0x0f == 8 && (uint16(head[0])<<8|uint16(head[1]))%31 == 0 {
		if zr, err := zlib.NewReader(br); err == nil {
			return zr
		}
	}
	return flate.NewReader(br)
}

// peekReader gives back bytes read ahead.
type peekReader struct {
	r    io.Reader
	back []byte
}

func (p *peekReader) unread(b []byte) { p.back = append(append([]byte(nil), b...), p.back...) }

func (p *peekReader) Read(b []byte) (int, error) {
	if len(p.back) > 0 {
		n := copy(b, p.back)
		p.back = p.back[n:]
		return n, nil
	}
	return p.r.Read(b)
}

// requestBody is what a request sends: its body, or what its
// body_stream's read returns. A streamed body needs a Content-Length or
// chunked transfer, as Ruby's does.
func requestBody(ctx object.Context, req *request) ([]byte, bool, error) {
	if s, ok := req.bodyString(); ok {
		return []byte(s), true, nil
	}
	if req.stream.IsZero() || req.stream.IsNil() {
		return nil, false, nil
	}
	te, _ := req.headers.Get("transfer-encoding")
	if !req.headers.Has("content-length") && !strings.EqualFold(te, "chunked") {
		return nil, false, ctx.Raise(object.ArgumentError, "Content-Length not given and Transfer-Encoding is not `chunked'")
	}
	v, err := ctx.Call(req.stream, "read")
	if err != nil {
		return nil, false, err
	}
	if v.IsNil() {
		return []byte{}, true, nil
	}
	return []byte(v.Str()), true, nil
}

// bodyString is a body as a String: in the encoding the connection's
// response_body_encoding names, else UTF-8 when it is, binary when not.
func bodyString(data []byte, enc string) object.Value {
	switch enc {
	case "ASCII-8BIT":
		return object.Bytes(data)
	case "US-ASCII":
		return object.NewString(string(data), str.USASCII)
	}
	if utf8.Valid(data) {
		return utf8String(string(data))
	}
	return object.Bytes(data)
}

// clientFor is the client a connection sends with: the host's, made not
// to follow redirects, as Ruby does not; with a transport of its own when
// the connection asks for what the host's transport does not do: a proxy,
// no certificate check, a local address, a fixed IP, TLS versions or a CA
// file. The host's transport must be an *http.Transport for that.
func clientFor(ctx object.Context, base *gohttp.Client, c conn) (*gohttp.Client, error) {
	cl := *base
	cl.CheckRedirect = func(*gohttp.Request, []*gohttp.Request) error { return gohttp.ErrUseLastResponse }
	key := c.transportKey()
	if key == "" {
		return &cl, nil
	}
	cache := ctx.State("net/http.transports", func() any { return &transportCache{m: map[transportID]gohttp.RoundTripper{}} }).(*transportCache)
	id := transportID{base: base, key: key}
	cache.mu.Lock()
	rt, ok := cache.m[id]
	cache.mu.Unlock()
	if ok {
		cl.Transport = rt
		return &cl, nil
	}
	var bt *gohttp.Transport
	switch t := base.Transport.(type) {
	case nil:
		bt = gohttp.DefaultTransport.(*gohttp.Transport)
	case *gohttp.Transport:
		bt = t
	default:
		return nil, ctx.Raise(socketError, "Failed to open TCP connection to %s:%d (the host's HTTP client cannot take %s)", c.address, c.port, c.transportNeeds())
	}
	t := bt.Clone()
	if c.extra.proxyAddress != "" {
		u := &neturl.URL{Scheme: "http", Host: net.JoinHostPort(c.extra.proxyAddress, strconv.FormatInt(c.extra.proxyPort, 10))}
		if c.extra.proxyUser != "" {
			u.User = neturl.UserPassword(c.extra.proxyUser, c.extra.proxyPass)
		}
		t.Proxy = func(*gohttp.Request) (*neturl.URL, error) { return u, nil }
	}
	tc := t.TLSClientConfig
	if tc == nil {
		tc = &tls.Config{}
	} else {
		tc = tc.Clone()
	}
	if c.verifyMode != nil && *c.verifyMode == 0 {
		tc.InsecureSkipVerify = true
	}
	if c.extra.verifyHostname != nil && !*c.extra.verifyHostname && !tc.InsecureSkipVerify {
		// Check the chain, not the name.
		tc.InsecureSkipVerify = true
		roots := tc.RootCAs
		tc.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no certificate")
			}
			opts := x509.VerifyOptions{Roots: roots, Intermediates: x509.NewCertPool()}
			for _, ic := range cs.PeerCertificates[1:] {
				opts.Intermediates.AddCert(ic)
			}
			_, err := cs.PeerCertificates[0].Verify(opts)
			return err
		}
	}
	if c.extra.minVersion != 0 {
		tc.MinVersion = c.extra.minVersion
	}
	if c.extra.maxVersion != 0 {
		tc.MaxVersion = c.extra.maxVersion
	}
	if c.extra.caFile != "" || c.extra.caPath != "" {
		pool, err := caPool(ctx, c.extra.caFile, c.extra.caPath)
		if err != nil {
			return nil, err
		}
		tc.RootCAs = pool
	}
	t.TLSClientConfig = tc
	if c.extra.localHost != "" || c.extra.localPort != 0 || c.extra.ipaddr != "" {
		d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		if c.extra.localHost != "" || c.extra.localPort != 0 {
			d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(c.extra.localHost), Port: int(c.extra.localPort)}
		}
		ipaddr := c.extra.ipaddr
		t.DialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
			if ipaddr != "" {
				_, port, _ := net.SplitHostPort(addr)
				addr = net.JoinHostPort(ipaddr, port)
			}
			return d.DialContext(dctx, network, addr)
		}
	}
	if c.extra.continueTimeout > 0 {
		t.ExpectContinueTimeout = time.Duration(c.extra.continueTimeout * float64(time.Second))
	}
	cache.mu.Lock()
	cache.m[id] = t
	cache.mu.Unlock()
	cl.Transport = t
	return &cl, nil
}

// transportCache keeps the transports clientFor made for the run, so a
// connection's settings reuse their connections from one request to the
// next.
type transportCache struct {
	mu sync.Mutex
	m  map[transportID]gohttp.RoundTripper
}

type transportID struct {
	base *gohttp.Client
	key  string
}

// caPool reads the certificates of ca_file, and of the .pem and .crt files
// in ca_path, from the files the host shares with the script: it needs
// file I/O allowed, as File.read does.
func caPool(ctx object.Context, file, dir string) (*x509.CertPool, error) {
	fsys, base := ctx.FileSystem()
	if fsys == nil || !ctx.IOAllowed("file") {
		return nil, ctx.Raise(sslError, "SSL_CTX_load_verify_locations: the host allows no file I/O to read the CA certificates; run the script with cameo --io=file")
	}
	abs := func(p string) string {
		if strings.HasPrefix(p, "/") {
			return p
		}
		return strings.TrimSuffix(base, "/") + "/" + p
	}
	pool := x509.NewCertPool()
	add := func(p string) error {
		data, err := afero.ReadFile(fsys, abs(p))
		if err != nil {
			return ctx.Raise(sslError, "SSL_CTX_load_verify_locations: %v", err)
		}
		if !pool.AppendCertsFromPEM(data) {
			return ctx.Raise(sslError, "SSL_CTX_load_verify_locations: no certificate in %s", p)
		}
		return nil
	}
	if file != "" {
		if err := add(file); err != nil {
			return nil, err
		}
	}
	if dir != "" {
		entries, err := afero.ReadDir(fsys, abs(dir))
		if err != nil {
			return nil, ctx.Raise(sslError, "SSL_CTX_load_verify_locations: %v", err)
		}
		for _, e := range entries {
			if !e.IsDir() && (strings.HasSuffix(e.Name(), ".pem") || strings.HasSuffix(e.Name(), ".crt")) {
				if err := add(strings.TrimSuffix(dir, "/") + "/" + e.Name()); err != nil {
					return nil, err
				}
			}
		}
	}
	return pool, nil
}

// canonicalOrder lists a Go header's names in a stable order.
func canonicalOrder(h gohttp.Header) []string {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	// Go's Header is a map; sort for a stable each_header.
	for i := 1; i < len(names); i++ {
		for j := i; j > 0 && names[j] < names[j-1]; j-- {
			names[j], names[j-1] = names[j-1], names[j]
		}
	}
	return names
}

// raise turns Go's error into the exception Ruby's Net::HTTP raises for
// the same failure; timer, when not nil, says which timeout ran over.
func raise(ctx object.Context, err error, c conn, timer *phaseTimer) error {
	var exc *object.Exception
	if errors.As(err, &exc) {
		return err
	}
	where := fmt.Sprintf("%s:%d", c.address, c.port)
	switch timer.firedPhase() {
	case phaseOpen:
		return ctx.Raise(openTimeout, "Failed to open TCP connection to %s (execution expired)", where)
	case phaseWrite:
		return ctx.Raise(writeTimeout, "Net::WriteTimeout with #<TCPSocket:(closed)>")
	case phaseRead:
		return ctx.Raise(readTimeout, "Net::ReadTimeout with #<TCPSocket:(closed)>")
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return ctx.Raise(socketError, "Failed to open TCP connection to %s (getaddrinfo: Name or service not known)", where)
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return ctx.Raise(econnrefused, "Failed to open TCP connection to %s (Connection refused - connect(2) for %s port %d)", where, object.QuoteString(c.address), c.port)
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return ctx.Raise(econnreset, "Connection reset by peer")
	}
	if errors.Is(err, syscall.EHOSTUNREACH) {
		return ctx.Raise(ehostunreach, "Failed to open TCP connection to %s (No route to host - connect(2) for %s port %d)", where, object.QuoteString(c.address), c.port)
	}
	if errors.Is(err, syscall.ENETUNREACH) {
		return ctx.Raise(enetunreach, "Failed to open TCP connection to %s (Network is unreachable - connect(2) for %s port %d)", where, object.QuoteString(c.address), c.port)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ctx.Raise(object.EOFError, "end of file reached")
	}
	var certErr *tls.CertificateVerificationError
	var hostErr x509.HostnameError
	var unknownAuth x509.UnknownAuthorityError
	if errors.As(err, &certErr) || errors.As(err, &hostErr) || errors.As(err, &unknownAuth) || strings.Contains(err.Error(), "tls:") {
		return ctx.Raise(sslError, "SSL_connect returned=1 errno=0 peeraddr=%s state=error: certificate verify failed (%v)", where, unwrapURL(err))
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
		return ctx.Raise(readTimeout, "Net::ReadTimeout with #<TCPSocket:(closed)>")
	}
	if errors.Is(err, context.Canceled) {
		return ctx.Raise(object.Interrupt, "")
	}
	if errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) || errors.Is(err, zlib.ErrHeader) || errors.Is(err, zlib.ErrChecksum) {
		return ctx.Raise(cameozlib.DataError(), "%v", err)
	}
	return ctx.Raise(socketError, "%v", unwrapURL(err))
}

// unwrapURL takes the "Get \"url\": " prefix off a url.Error.
func unwrapURL(err error) error {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err
		}
		if _, isURL := err.(interface{ Timeout() bool }); !isURL {
			return err
		}
		err = u
	}
}

// quietContext is the Context the library parses a URI with where no
// interpreter is at hand: it raises into a plain error.
type quietContext struct{}

func (quietContext) Call(recv object.Value, name string, args ...object.Value) (object.Value, error) {
	return object.Value{}, errors.New("no interpreter")
}
func (quietContext) CallWith(recv object.Value, name string, args []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
	return object.Value{}, errors.New("no interpreter")
}
func (quietContext) Yield(block object.Value, args ...object.Value) (object.Value, error) {
	return object.Value{}, errors.New("no interpreter")
}
func (quietContext) Block(f func(args []object.Value) (object.Value, error)) object.Value {
	return object.Nil
}
func (quietContext) Raise(cls *object.Class, format string, args ...any) error {
	return &object.Exception{Cls: cls, Message: fmt.Sprintf(format, args...)}
}
func (quietContext) Inspect(v object.Value) (string, error) { return object.Key(v), nil }
func (quietContext) ToS(v object.Value) (string, error)     { return v.Str(), nil }
func (quietContext) Equal(a, b object.Value) (bool, error) {
	return object.Key(a) == object.Key(b), nil
}
func (quietContext) Compare(a, b object.Value) (int, error) {
	return strings.Compare(object.Key(a), object.Key(b)), nil
}
func (quietContext) Write(stderr bool, s string) error { return nil }
func (quietContext) RespondsTo(v object.Value, name string) bool {
	return v.Class().Lookup(name) != nil
}
func (quietContext) Rand() *object.Random                   { return nil }
func (quietContext) Const(name string) (object.Value, bool) { return object.Value{}, false }
func (quietContext) AtExit(block object.Value)              {}
func (quietContext) File() string                           { return "" }
func (quietContext) IOAllowed(lib string) bool              { return false }
func (quietContext) FileSystem() (afero.Fs, string)         { return nil, "" }
func (quietContext) Required(name string) bool              { return false }
func (quietContext) State(name string, init func() any) any { return init() }

// protogenNumber is protogen.FieldNumber, named here so request.go reads
// without the import.
func protogenNumber(name string, taken func(int64) bool) int64 {
	return protogen.FieldNumber(name, taken)
}

// Request is one request another library sends through this library's
// transport with Do: the method, the URL, the header fields in order,
// and the body, nil for none.
type Request struct {
	Method  string
	URL     string
	Headers [][2]string
	Body    *string
}

// Reply is what Do read back: the status, its message, the header fields
// by lower-case name with their values joined by ", ", and the body,
// inflated when it came compressed.
type Reply struct {
	Status  int
	Message string
	Headers [][2]string
	Body    []byte
}

// Do sends r for library, another library that reaches the network
// through this one's transport, as simple/http does: the request needs
// library allowed (AllowIO("network") or AllowIO(library)), not net/http,
// and the host's client. It raises what net/http raises for a failure.
func Do(ctx object.Context, library string, r Request) (Reply, error) {
	u, err := neturl.Parse(r.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Reply{}, ctx.Raise(object.ArgumentError, "not an http(s) URL: %s", r.URL)
	}
	var port *int64
	if p := u.Port(); p != "" {
		n, _ := strconv.ParseInt(p, 10, 64)
		port = &n
	}
	c := newConn(u.Hostname(), port, u.Scheme == "https")
	c.library = library
	path := u.RequestURI()
	req := newRequest(genericRequestClass, strings.ToUpper(r.Method), path, nil)
	req.reqBody = r.Body != nil
	req.resBody = req.method != "HEAD"
	req.decode = req.resBody
	req.headers.Set("host", hostHeader(c))
	for _, h := range r.Headers {
		if strings.EqualFold(h[0], "accept-encoding") {
			req.decode = false
		}
		if _, err := checkCRLF(ctx, h[1]); err != nil {
			return Reply{}, err
		}
		req.headers.Set(h[0], h[1])
	}
	if r.Body != nil {
		req.body = utf8String(*r.Body)
	}
	res, live, err := send(ctx, c, req)
	if err != nil {
		return Reply{}, err
	}
	data, err := live.readAll()
	if err != nil {
		return Reply{}, raise(ctx, err, c, live.timer)
	}
	res.withLive(live)
	out := Reply{Status: res.code, Message: res.message, Body: data}
	for _, name := range res.headers.names {
		v, _ := res.headers.Get(name)
		out.Headers = append(out.Headers, [2]string{name, v})
	}
	return out, nil
}
