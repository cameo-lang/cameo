// Command todos runs a cameo script that talks to a JSON API with
// Simple::HTTP, the simple-http gem written in cameo over net/http.
//
// The program serves the API itself, a list of todos on loopback, then
// loads todos.cameo, allows it simple/http and gives it an HTTP client:
// without both, a script reaches no network, and with simple/http alone
// it cannot require net/http.
//
//	go run ./examples/todos
package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/cameo-lang/cameo/src/cameo"
	"github.com/cameo-lang/cameo/src/cameoio"
	"github.com/spf13/afero"
)

//go:embed todos.cameo
var scripts embed.FS

type todo struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

// api serves /todos: GET lists them, POST adds one; /todos/<id>: GET
// reads one, PATCH changes it.
func api() http.Handler {
	var mu sync.Mutex
	var todos []todo
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/todos" {
			switch r.Method {
			case http.MethodGet:
				reply(w, 200, todos)
			case http.MethodPost:
				var t todo
				json.NewDecoder(r.Body).Decode(&t)
				t.ID = len(todos) + 1
				todos = append(todos, t)
				reply(w, 201, t)
			}
			return
		}
		id, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/todos/"))
		if err != nil || id < 1 || id > len(todos) {
			reply(w, 404, map[string]string{"error": "no todo " + strings.TrimPrefix(r.URL.Path, "/todos/")})
			return
		}
		if r.Method == http.MethodPatch {
			json.NewDecoder(r.Body).Decode(&todos[id-1])
			todos[id-1].ID = id
		}
		reply(w, 200, todos[id-1])
	})
}

// run serves the API, runs the script against it, and writes what the
// script prints to stdout.
func run(stdout, stderr io.Writer) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	go http.Serve(ln, api())

	env := cameoio.New(afero.FromIOFS{FS: scripts}, ".", nil, stdout, stderr)
	prog, err := cameo.Load("todos.cameo", env)
	if err != nil {
		return err
	}
	prog.Args([]string{"http://" + ln.Addr().String()})
	prog.AllowIO("simple/http")
	prog.HTTPClient(&http.Client{})
	return prog.Run()
}

func main() {
	if err := run(os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
