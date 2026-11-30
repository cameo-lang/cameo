package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
	"github.com/cameo-lang/cameo/src/cameo"
	"github.com/cameo-lang/cameo/src/cameoio"
)

// simpleHTTPServer serves what Simple::HTTP is tried against: a JSON echo
// of the request, a redirection, a chain of them, and error statuses.
func simpleHTTPServer(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		user, pass, _ := r.BasicAuth()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]string{
			"verb": r.Method, "path": r.URL.RequestURI(), "body": string(body),
			"type": r.Header.Get("Content-Type"), "x": r.Header.Get("X-Default") + r.Header.Get("X-A"), "auth": user + ":" + pass,
		})
	})
	mux.HandleFunc("/text", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "plain text")
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/echo?from=moved", 302) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", 302) })
	mux.HandleFunc("/missing", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no such thing", 404) })
	mux.HandleFunc("/broken", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 503) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestSimpleHTTPSendsAndParsesJSON(t *testing.T) {
	srv := simpleHTTPServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
require "simple/http"
http = Simple::HTTP.new(base_url: BASE)
res = http.get("/echo", {"X-A" => "1"})
p [res.class, res.status, res.media_type, res.success?, res.content["verb"], res.content["x"]]
p http.checked_get("echo")["path"]
p http.checked_post("/echo", {name: "Ada", tags: ["a"]}).values_at("verb", "type", "body")
p http.checked_put("/echo", "raw", {"Content-Type" => "text/plain"}).values_at("verb", "type", "body")
p http.checked_patch("/echo", [1, 2])["body"], http.checked_delete("/echo")["verb"]
p http.checked_get("/text"), http.head("/echo").body, http.checked_head("/echo").status
`)
	assert.Equals(t, out, `[Simple::HTTP::Response, 200, "application/json", true, "GET", "1"]
"/echo"
["POST", "application/json", "{\"name\":\"Ada\",\"tags\":[\"a\"]}"]
["PUT", "text/plain", "raw"]
"[1,2]"
"DELETE"
"plain text"
nil
200
`)
}

func TestSimpleHTTPSettingsAreCopies(t *testing.T) {
	srv := simpleHTTPServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
require "simple/http"
http = Simple::HTTP.new(base_url: BASE)
http.default_headers = {"X-Default" => "d"}
http.default_params = {"lang" => "en"}
http.basic_auth = ["ada", "s3cret"]
p http.checked_get("/echo", {"X-A" => "a"}).values_at("path", "x", "auth")
plain = Simple::HTTP.new(base_url: BASE)
p plain.checked_get("/echo").values_at("path", "x", "auth")
u = URI(BASE)
p Simple::HTTP.new.checked_get("http://bob:pw@#{u.host}:#{u.port}/echo")["auth"]
`)
	assert.Equals(t, out, `["/echo?lang=en", "da", "ada:s3cret"]
["/echo", "", ":"]
"bob:pw"
`)
}

func TestSimpleHTTPFollowsRedirectionsAndRaisesForStatuses(t *testing.T) {
	srv := simpleHTTPServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
require "simple/http"
http = Simple::HTTP.new(base_url: BASE)
p http.checked_get("/moved")["path"]
http.follows_redirections = false
p http.get("/moved").status, http.get("/moved").headers["location"]
http.follows_redirections = true
begin
  http.get("/loop")
rescue Simple::HTTP::TooManyRedirections => e
  p e.class, e.location, e.message.end_with?("too many redirections (latest to /loop)")
end
[["/missing", Simple::HTTP::Status4XXError], ["/broken", Simple::HTTP::Status5XXError]].each do |path, cls|
  begin
    http.checked_get(path)
  rescue Simple::HTTP::StatusError => e
    p [e.class == cls, e.status, e.verb, e.message.sub(BASE, "")]
  end
end
p http.get("/missing").status
`)
	assert.Equals(t, out, `"/echo?from=moved"
302
"/echo?from=moved"
Simple::HTTP::TooManyRedirections
"/loop"
true
[true, 404, "GET", "GET /missing #404 Not Found"]
[true, 503, "GET", "GET /broken #503 Service Unavailable"]
404
`)
}

func TestSimpleHTTPBuildsURLsAndRecords(t *testing.T) {
	srv := simpleHTTPServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
require "simple/http"
p Simple::HTTP.build_url("http://x/a/", "b", "/c", {q: "a b", none: nil, empty: ""}, {n: 1})
p Simple::HTTP.build_url("http://x/a?k=v", {q: 1})
p Simple::HTTP::Request.build(verb: "GET", url: "http://ada:secret@h/x").to_s
class Echo
  string :verb
  string :path
  string :body
  string :type
  string :x
  string :auth
end
http = Simple::HTTP.new(base_url: BASE)
e = http.checked_get("/echo", {}, into: Echo)
p [e.class, e.verb, e.path]
`)
	assert.Equals(t, out, `"http://x/a/b/c?q=a+b&n=1"
"http://x/a?k=v&q=1"
"GET http://ada:xxxxxx@h/x"
[Echo, "GET", "/echo"]
`)
}

// Without simple/http allowed, a script cannot load it.
func TestSimpleHTTPNeedsToBeAllowed(t *testing.T) {
	out := runScript(t, `begin
  require "simple/http"
rescue LoadError => e
  puts e.message
end`)
	assert.Equals(t, out, "cannot load such file -- simple/http: the host allows no network I/O; run the script with cameo --io=network, or let the program say AllowIO(\"network\") or AllowIO(\"simple/http\")\n")
}

// A program that allows simple/http alone lets a script make requests
// through Simple::HTTP, and not through net/http: Net stays undefined, and
// require "net/http" raises.
func TestSimpleHTTPAloneLeavesNetHTTPClosed(t *testing.T) {
	srv := simpleHTTPServer(t)
	var stdout, stderr bytes.Buffer
	prog, err := cameo.LoadFromString("t.cameo", `require "simple/http"
p Simple::HTTP.new(base_url: "`+srv.URL+`").checked_get("/echo")["verb"]
p defined?(Net)
begin
  require "net/http"
rescue LoadError => e
  puts e.message.include?("net/http")
end`, cameoio.Streams(&stdout, &stderr))
	assert.NoError(t, err)
	prog.AllowIO("simple/http")
	prog.HTTPClient(srv.Client())
	if err := prog.Run(); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	assert.Equals(t, stdout.String(), "\"GET\"\nnil\ntrue\n")
}

// A 304, or a 3xx without a Location, is the response. A 307 or 308
// resends the request; the others become a GET. The headers go along,
// the credentials only to the origin the call started at.
func TestSimpleHTTPFollowsRedirectionsAsTheyAsk(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "other auth=%q token=%q", r.Header.Get("Authorization"), r.Header.Get("X-Token"))
	}))
	t.Cleanup(other.Close)
	srv := simpleHTTPServer(t)
	mux := srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("/304", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(304) })
	mux.HandleFunc("/to-other", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL+"/x", 302) })
	mux.HandleFunc("/keep", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/echo", 308) })
	mux.HandleFunc("/see-other", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/echo", 303) })
	out := runNetScript(t, srv.Client(), srv.URL, `
require "simple/http"
http = Simple::HTTP.new(base_url: BASE)
http.default_headers = {"X-Token" => "t", "X-Default" => "d"}
http.basic_auth = ["u", "p"]
p http.get("/304").status
puts http.checked_get("/to-other")
p http.checked_post("/keep", {a: 1}).values_at("verb", "body", "type", "auth")
p http.checked_post("/see-other", {a: 1}).values_at("verb", "body", "type", "auth")
p http.checked_get("/moved").values_at("verb", "x")
`)
	assert.Equals(t, out, `304
other auth="" token="t"
["POST", "{\"a\":1}", "application/json", "u:p"]
["GET", "", "", "u:p"]
["GET", "d"]
`)
}

// A user or password in the URL is percent-decoded, a + left as it is.
func TestSimpleHTTPDecodesTheURLsUser(t *testing.T) {
	srv := simpleHTTPServer(t)
	out := runNetScript(t, srv.Client(), srv.URL, `
require "simple/http"
u = URI(BASE)
p Simple::HTTP.new.checked_get("http://a%2Bb+c:p%40q@#{u.host}:#{u.port}/echo")["auth"]
`)
	assert.Equals(t, out, "\"a+b+c:p@q\"\n")
}
