package tests

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cameo-lang/cameo/src/assert"
	"github.com/cameo-lang/cameo/src/cameo"
	"github.com/cameo-lang/cameo/src/cameoio"
)

// streamServer serves what the tests of bodies, forms and connections
// fetch: compressed bodies, a body sent in pieces, repeated header
// fields, an echo of the request whole, and a connection that drops.
func streamServer(t *testing.T) *httptest.Server {
	var drops atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/gzip", func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		zw.Write([]byte("zipped body"))
		zw.Close()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", fmt.Sprint(b.Len()))
		w.Write(b.Bytes())
	})
	mux.HandleFunc("/deflate", func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		zw := zlib.NewWriter(&b)
		zw.Write([]byte("deflated body"))
		zw.Close()
		w.Header().Set("Content-Encoding", "deflate")
		w.Write(b.Bytes())
	})
	mux.HandleFunc("/pieces", func(w http.ResponseWriter, r *http.Request) {
		for i := range 3 {
			fmt.Fprintf(w, "piece%d;", i)
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	})
	mux.HandleFunc("/stall", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "first;")
		w.(http.Flusher).Flush()
		time.Sleep(time.Second)
		fmt.Fprint(w, "late")
	})
	mux.HandleFunc("/cookies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "a=1; Expires=Wed, 21 Oct 2026 07:28:00 GMT")
		w.Header().Add("Set-Cookie", "b=2")
		w.Header().Set("Content-Range", "bytes 10-19/100")
	})
	mux.HandleFunc("/raw", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s te=%v cl=%d type=%s auth=%s\n%s", r.Method, r.RequestURI, r.TransferEncoding, r.ContentLength,
			r.Header.Get("Content-Type"), r.Header.Get("Proxy-Authorization"), body)
	})
	mux.HandleFunc("/drop-once", func(w http.ResponseWriter, r *http.Request) {
		if drops.Add(1) == 1 {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		fmt.Fprint(w, "second try")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestNetHTTPInflatesWhatItAskedToBeCompressed(t *testing.T) {
	srv := streamServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
res = Net::HTTP.get_response(URI("#{BASE}/gzip"))
p [res.body, res["content-encoding"], res["content-length"], res.decode_content]
p Net::HTTP.get(URI("#{BASE}/deflate"))
raw = Net::HTTP.get_response(URI("#{BASE}/gzip"), "Accept-Encoding" => "gzip")
p [raw.body.bytesize > 11, raw["content-encoding"], raw.decode_content]
`)
	assert.Equals(t, out, `["zipped body", nil, "11", true]
"deflated body"
[true, "gzip", false]
`)
}

func TestNetHTTPReadsTheBodyAsItComes(t *testing.T) {
	srv := streamServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
u = URI("#{BASE}/pieces")
Net::HTTP.start(u.host, u.port) do |http|
  http.request(Net::HTTP::Get.new("/pieces")) do |res|
    p res.inspect
    res.read_body { |piece| p piece }
    begin
      res.read_body { |piece| }
    rescue IOError => e
      puts e.message
    end
  end
  res = http.get("/pieces") { |segment| p segment }
  p [res.class, res.body]
  res = http.request_get("/pieces") { |r| p r.body }
  p res.body
end
Net::HTTP.get_response(u) { |res| p res.read_body }
`)
	assert.Equals(t, out, `"#<Net::HTTPOK 200 OK readbody=false>"
"piece0;"
"piece1;"
"piece2;"
Net::HTTPOK#read_body called twice
"piece0;"
"piece1;"
"piece2;"
[Net::HTTPOK, nil]
"piece0;piece1;piece2;"
"piece0;piece1;piece2;"
"piece0;piece1;piece2;"
`)
}

func TestNetHTTPTimesOutAReadThatStalls(t *testing.T) {
	srv := streamServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
u = URI("#{BASE}/stall")
begin
  Net::HTTP.start(u.host, u.port, read_timeout: 0.2) { |http| http.get("/stall") }
rescue Net::ReadTimeout => e
  p e.class, e.is_a?(Timeout::Error)
end
`)
	assert.Equals(t, out, "Net::ReadTimeout\ntrue\n")
}

func TestNetHTTPKeepsTheValuesOfAFieldApart(t *testing.T) {
	srv := streamServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
res = Net::HTTP.get_response(URI("#{BASE}/cookies"))
p res.get_fields("set-cookie"), res["set-cookie"], res.to_hash["set-cookie"].size
p res.content_range, res.range_length
req = Net::HTTP::Get.new("/x")
req = req.add_field("X-A", "1")
req = req.add_field("X-A", "2")
p req.get_fields("x-a"), req["x-a"]
begin
  req["X-B"] = "a\r\nb"
rescue ArgumentError => e
  puts e.message
end
`)
	assert.Equals(t, out, `["a=1; Expires=Wed, 21 Oct 2026 07:28:00 GMT", "b=2"]
"a=1; Expires=Wed, 21 Oct 2026 07:28:00 GMT, b=2"
2
10..19
10
["1", "2"]
"1, 2"
header field value cannot include CR/LF
`)
}

func TestNetHTTPSendsFormsAndStreamedBodies(t *testing.T) {
	srv := streamServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
require "stringio"
u = URI("#{BASE}/raw")
Net::HTTP.start(u.host, u.port) do |http|
  req = Net::HTTP::Post.new("/raw")
  req = req.set_form({"q" => "a b", "n" => "1"})
  puts http.request(req).body
  req = Net::HTTP::Post.new("/raw")
  req = req.set_form([["name", "Ada"], ["file", "data\n", {filename: "a\"b.txt", content_type: "text/plain"}]], "multipart/form-data", {boundary: "XYZ"})
  puts http.request(req).body.gsub("\r\n", "|")
  req = Net::HTTP::Post.new("/raw", "Content-Length" => "8", "Content-Type" => "text/plain")
  req = req.body_stream = StringIO.new("streamed")
  puts http.request(req).body
  puts http.request(Net::HTTP::Put.new("/raw", "Content-Type" => "text/plain"), StringIO.new("chunks")).body
  begin
    req = Net::HTTP::Post.new("/raw")
    req = req.set_form({}, "text/csv")
  rescue ArgumentError => e
    puts e.message
  end
end
`)
	assert.Equals(t, out, `POST /raw te=[] cl=9 type=application/x-www-form-urlencoded auth=
q=a+b&n=1
POST /raw te=[] cl=176 type=multipart/form-data; boundary=XYZ auth=
--XYZ|Content-Disposition: form-data; name="name"||Ada|--XYZ|Content-Disposition: form-data; name="file"; filename="a\"b.txt"|Content-Type: text/plain||data
|--XYZ--|
POST /raw te=[] cl=8 type=text/plain auth=
streamed
PUT /raw te=[chunked] cl=-1 type=text/plain auth=
chunks
invalid enctype: text/csv
`)
}

func TestNetHTTPGoesThroughAProxy(t *testing.T) {
	srv := streamServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
u = URI(BASE)
proxy = Net::HTTP::Proxy(u.host, u.port, "user", "secret")
p proxy.proxy_class?, proxy.proxy_address == u.host, Net::HTTP.proxy_class?
http = proxy.new("example.com", 80)
p http.proxy?, http.proxy_user, http.proxy_uri.class
puts http.get("/raw").body
http = Net::HTTP.new("example.com", 80, u.host, u.port)
p http.proxy?, http.proxy_port == u.port
puts http.get("/raw").body
p Net::HTTP.new("example.com", 80, nil).proxy?, Net::HTTP.new("example.com").proxy_from_env?
`)
	assert.Equals(t, out, `true
true
false
true
"user"
URI::HTTP
GET http://example.com/raw te=[] cl=0 type= auth=Basic dXNlcjpzZWNyZXQ=
true
true
GET http://example.com/raw te=[] cl=0 type= auth=
false
true
`)
}

func TestNetHTTPRetriesAnIdempotentRequestOnADroppedConnection(t *testing.T) {
	srv := streamServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
u = URI(BASE)
p Net::HTTP.start(u.host, u.port) { |http| http.get("/drop-once").body }
`)
	assert.Equals(t, out, "\"second try\"\n")
	srv = streamServer(t)
	out = runNetScript(t, srv.Client(), srv.URL, `
u = URI(BASE)
begin
  Net::HTTP.start(u.host, u.port, max_retries: 0) { |http| http.get("/drop-once") }
rescue EOFError => e
  p e.class
end
`)
	assert.Equals(t, out, "EOFError\n")
}

func TestNetHTTPSetsAndReadsRanges(t *testing.T) {
	out := runAllowed(t, `require "net/http"
req = Net::HTTP::Get.new("/x")
[[0..9], [10..-1], [-5..-1], [5], [-5], [10, 5], [0...10]].each do |args|
  r = req.set_range(*args)
  p [r["range"], r.range]
end
p req.set_range(nil)["range"]
begin
  req.set_range(5..2)
rescue Net::HTTPHeaderSyntaxError => e
  puts e.message
end`)
	assert.Equals(t, out, `["bytes=0-9", [0..9]]
["bytes=10-", [10..-1]]
["bytes=-5", [-5..-1]]
["bytes=0-4", [0..4]]
["bytes=-5", [-5..-1]]
["bytes=10-14", [10..14]]
["bytes=0-9", [0..9]]
nil
must be .first < .last
`)
}

// HTTPResponse.new, read_new over a Net::BufferedIO, and the classes a
// script makes and mixes into, need no network.
func TestNetHTTPMakesResponsesAndRequestsWithoutTheNetwork(t *testing.T) {
	out := runAllowed(t, `require "net/http"
require "stringio"
socket = Net::BufferedIO.new(StringIO.new("HTTP/1.1 404 Not Found\r\nContent-Type: text/plain\r\nContent-Length: 5\r\n\r\nnope!extra"))
res = Net::HTTPResponse.read_new(socket)
p [res.class, res.code, res.message, res.http_version, res["content-type"], res.inspect]
res.reading_body(socket, true) { p res.body }
p [res.body, res.inspect, socket.read_all]
r = Net::HTTPServerError.new("1.1", "5xx", "bad")
p [r.code, r.error_type, r.header.code]
begin
  r.value
rescue Net::HTTPFatalError => e
  p [e.message, e.response.code]
end
p Net::HTTPSuccess.new("1.1", "2xx", "ok").value
req = Net::HTTPGenericRequest.new("purge", false, true, "/cache", "X-A" => "1")
p [req.method, req.path, req.request_body_permitted?, req.response_body_permitted?, req.body_exist?, req["x-a"]]
class AppError < StandardError
  include Net::HTTPExceptions
end
e = AppError.new("failed", "the response")
p [e.message, e.response]
p Net::HTTP.socket_type, Net::HTTPHeader::MAX_KEY_LENGTH`)
	assert.Equals(t, out, `[Net::HTTPNotFound, "404", "Not Found", "1.1", "text/plain", "#<Net::HTTPNotFound 404 Not Found readbody=false>"]
"nope!"
["nope!", "#<Net::HTTPNotFound 404 Not Found readbody=true>", "extra"]
["5xx", Net::HTTPFatalError, "5xx"]
["5xx \"bad\"", "5xx"]
nil
["PURGE", "/cache", false, true, true, "1"]
["failed", "the response"]
Net::BufferedIO
1024
`)
}

func TestNetHTTPConnectionSettingsReadBack(t *testing.T) {
	out := runAllowed(t, `require "net/http"
http = Net::HTTP.new("example.com", 443)
http.use_ssl = true
http.verify_mode = OpenSSL::SSL::VERIFY_NONE
http.verify_hostname = false
http.min_version = :TLS1_2
http.ca_file = "/etc/ssl/ca.pem"
http.local_host = "127.0.0.1"
http.continue_timeout = 1
http.response_body_encoding = "ASCII-8BIT"
http.ciphers = "HIGH"
p [http.verify_mode, http.verify_hostname, http.min_version, http.ca_file, http.local_host, http.continue_timeout, http.response_body_encoding, http.ciphers]
begin
  http.response_body_encoding = "ISO-8859-1"
rescue ArgumentError => e
  puts e.message
end
begin
  http.min_version = :SSL2
rescue ArgumentError => e
  puts e.message
end`)
	assert.Equals(t, out, `[0, false, :TLS1_2, "/etc/ssl/ca.pem", "127.0.0.1", 1, "ASCII-8BIT", "HIGH"]
unsupported encoding: ISO-8859-1 (cameo's strings are UTF-8, US-ASCII or ASCII-8BIT)
unknown SSL method `+"`SSL2'"+`
`)
}

// verify_mode VERIFY_NONE takes a certificate the host's client does not
// trust, which it refuses otherwise.
func TestNetHTTPVerifyNoneTakesAnUntrustedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "secure")
	}))
	t.Cleanup(srv.Close)
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	out := runNetScript(t, &http.Client{}, srv.URL, `
begin
  Net::HTTP.start("127.0.0.1", `+port+`, use_ssl: true) { |http| http.get("/") }
rescue OpenSSL::SSL::SSLError => e
  p e.class
end
p Net::HTTP.start("127.0.0.1", `+port+`, use_ssl: true, verify_mode: OpenSSL::SSL::VERIFY_NONE) { |http| http.get("/").body }
`)
	assert.Equals(t, out, "OpenSSL::SSL::SSLError\n\"secure\"\n")
}

// set_debug_output writes what goes over the connection to the IO.
func TestNetHTTPWritesTheDebugOutput(t *testing.T) {
	srv := streamServer(t)
	var stdout, stderr bytes.Buffer
	prog, err := cameo.LoadFromString("t.cameo", `require "net/http"
u = URI("`+srv.URL+`/pieces")
http = Net::HTTP.new(u.host, u.port)
http = http.set_debug_output($stderr)
http.start { |h| h.get("/pieces") }`, cameoio.Streams(&stdout, &stderr))
	assert.NoError(t, err)
	prog.AllowIO("network")
	prog.HTTPClient(srv.Client())
	assert.NoError(t, prog.Run())
	for _, want := range []string{"opening connection to 127.0.0.1:", "<- \"GET /pieces HTTP/1.1\\r\\n", "-> \"HTTP/1.1 200 OK\\r\\n\"", "reading 21 bytes...", "Conn keep-alive"} {
		assert.True(t, strings.Contains(stderr.String(), want), "debug output lacks %q:\n%s", want, stderr.String())
	}
}

// runAllowed runs src where the program allows network I/O and gives no
// client: net/http loads, and makes requests and responses without
// sending any.
func runAllowed(t *testing.T, src string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	prog, err := cameo.LoadFromString("t.cameo", src, cameoio.Streams(&stdout, &stderr))
	assert.NoError(t, err)
	prog.AllowIO("network")
	if err := prog.Run(); err != nil {
		t.Fatalf("failed: %v\nstderr: %s", err, stderr.String())
	}
	return stdout.String()
}

// An async call cannot be the first to load net/http, whose constants
// every call shares; once the program loaded it, every call has it.
func TestNetHTTPLoadsAtTheTopLevelNotInAnAsyncCall(t *testing.T) {
	out := runAllowed(t, `include Cameo
class F
  def go(i)
    require "net/http"
    Net::HTTP.default_port
  rescue LoadError => e
    e.message
  end
end
p (await (1..50).map { |i| async F.new, :go, i }).uniq
require "net/http"
p (await (1..400).map { |i| async F.new, :go, i }).uniq`)
	assert.Equals(t, out, "[\"cannot load net/http from an async call: require it at the top level\"]\n[80]\n")
}

// An IPv6 literal is reached without the URI's brackets, and named with
// them in the Host header.
func TestNetHTTPReachesAnIPv6Literal(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback:", err)
	}
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "host=%s", r.Host)
	})}}
	srv.Start()
	t.Cleanup(srv.Close)
	port := ln.Addr().(*net.TCPAddr).Port
	out := runNetScript(t, srv.Client(), srv.URL, fmt.Sprintf(`
p Net::HTTP.get(URI("http://[::1]:%d/x"))
p Net::HTTP.new("::1", %d).get("/x").body
`, port, port))
	assert.Equals(t, out, fmt.Sprintf("\"host=[::1]:%d\"\n\"host=[::1]:%d\"\n", port, port))
}

// net/https is net/http: AllowIO("net/http") lets a script require either
// and send with it.
func TestNetHTTPSIsAllowedAsNetHTTP(t *testing.T) {
	srv := streamServer(t)
	var stdout, stderr bytes.Buffer
	prog, err := cameo.LoadFromString("t.cameo", `require "net/https"
p Net::HTTP.get(URI("`+srv.URL+`/pieces"))`, cameoio.Streams(&stdout, &stderr))
	assert.NoError(t, err)
	prog.AllowIO("net/http")
	prog.HTTPClient(srv.Client())
	if err := prog.Run(); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	assert.Equals(t, stdout.String(), "\"piece0;piece1;piece2;\"\n")
	out := runScript(t, `begin
  require "net/https"
rescue LoadError => e
  puts e.message
end`)
	assert.True(t, strings.Contains(out, `AllowIO("net/http")`), "the message names the permission: %s", out)
}
