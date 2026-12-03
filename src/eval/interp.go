// Package eval runs cameo programs: it compiles the syntax package's AST
// to the IR (package ir) and runs that over the object package's values.
// The design is in doc/design/cameo.md and doc/design/ir.md.
package eval

import (
	"errors"
	"fmt"
	"github.com/spf13/afero"
	"io"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/cameo-lang/cameo/src/cameopb"
	"github.com/cameo-lang/cameo/src/lib"
	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/protogen"
	"github.com/cameo-lang/cameo/src/syntax"
)

// Interp is one interpreter: a top-level scope, the standard output and
// error streams, and the constants the script defines. Workers started by
// async get interpreters of their own.
type Interp struct {
	// toSPlain is what plainToS found under the generation toSGen of
	// the classes, once toSKnown is set.
	toSPlain, toSKnown bool
	toSGen             uint64
	// IgnoreMutationErrors makes a call of one of Ruby's mutators return
	// its result on a copy instead of raising; see mutate.go.
	IgnoreMutationErrors bool
	// httpClient is the client the network libraries send their requests
	// with (SetHTTPClient); nil leaves the program without one, and a
	// request raises SocketError.
	httpClient *http.Client
	// headerSecrets is what simple/http puts the host's secrets into a
	// request's header with (SetHeaderSecrets); nil leaves a header as
	// the script wrote it.
	headerSecrets  func(host, value string) (string, error)
	stdout, stderr io.Writer
	outMu          *sync.Mutex
	file           string
	// mainClass is the class of the top-level self: top-level defs are its
	// methods, so one interpreter's definitions never reach another's.
	mainClass *object.Class
	main      *object.Instance
	top       *Env
	// consts are the script's top-level constants, looked up after the
	// lexical scopes and before the builtin classes.
	consts map[string]object.Value
	proto  *protogen.Registry
	// promises is every promise of the run, shared with its workers, so the
	// run can wait for the calls async started and report the failures
	// nobody awaited.
	promises *promises
	// acts is the activations the interpreter is running, the innermost
	// last (stack.go).
	acts []*machine
	// free is machines of activations that ended, which the next calls
	// run on (machine.go).
	free []*machine
	// tailFrames is how many activations that made a tail call are kept
	// in a row, 0 for none (KeepTailFrames).
	tailFrames int
	// paramsBy is the parameter lists of the procs the interpreter
	// called, by unit and index; paramsUnit and paramsList are the unit
	// asked for last and its lists (paramsOf).
	paramsBy   map[*cameopb.Unit][]*params
	paramsUnit *cameopb.Unit
	paramsList []*params
	// flatBy and flatList are the flat code of the procs the interpreter
	// called, kept as the parameter lists are (flatOfProc).
	flatBy   map[*cameopb.Unit][]lowered
	flatList []lowered
	// symsUnit and symsList are the unit whose names were asked for as
	// Syms last, and those Syms (symsOf).
	symsUnit *cameopb.Unit
	symsList *unitNames
	// loops counts the loops running the activations: one for the run,
	// and one more for each call Go code makes into the evaluator while
	// it runs.
	loops int
	// pausable is set while Run runs a statement of the script: a pause
	// then stops the run before its next instruction, when one loop
	// alone runs. frozen is the activations the run paused in, which
	// Dump writes, and dumping their frames and scopes while it does.
	// resuming is the frames and scopes of the dump a run resumes from
	// while it is read, and resumed its activations, which Run continues.
	pausable bool
	// handles is the handles of the dump a run resumed from (handles.go).
	handles *handleTable
	// settles is, for a worker, the promise its call settles.
	settles *Promise
	// wakeCalls and wakeWorkers are the calls and the workers of the dump
	// a run resumed from, until Run starts them (wake).
	wakeCalls   []*cameopb.Dump_Call
	wakeWorkers []*cameopb.Dump_Worker
	frozen      []*machine
	dumping     *stackDump
	resuming    *stackRestore
	resumed     []*machine
	// restored holds the classes of the dump the run resumed from, by the
	// id the dump refers to them with; nil for a run that began at its
	// start.
	restored map[string]*object.Class
	// cameoTop is set once the script included Cameo at the top level,
	// which brings async and the rest of Cameo to every method.
	cameoTop bool
	// snap is the top level as the workers async starts see it, shared by
	// every worker started since the top level last changed; nil when it
	// changed. A worker's own top level is its snapshot's, which it never
	// changes.
	snap *topLevel
	// code is what the program's interpreters share; see code.go.
	code *code
	// rng is this interpreter's generator; see Rand.
	rng *object.Random
	// loaded is the libraries require has loaded, which a second require
	// of answers false.
	loaded map[string]bool
	// isWorker marks an interpreter async made to run one call: its top
	// level is a snapshot of the script's, shared by every worker.
	isWorker bool
	// exits are the blocks at_exit registered, shared with the workers; Run
	// runs them when the script ends.
	exits *exitHandlers
	// allowIO is what AllowIO enabled: kinds of I/O, "all", or libraries
	// by require path; see IOAllowed.
	allowIO map[string]bool
	// fsys is the file system the host gave the script, and fsDir the
	// directory in it relative paths start at (FileSystem).
	fsys  afero.Fs
	fsDir string
	// states are what libraries keep for the run, by name; see State.
	states *libStates
	// stop ends the run, and is shared with the workers; see Stop.
	stop *stopper
	// catches are the tags of the catch blocks running, innermost last.
	catches []*catchTag
	// rescuing is the exception the innermost running rescue clause
	// rescued, Ruby's $!; nil outside one.
	rescuing *object.Exception
	// last is the value of the last top-level expression Run evaluated.
	last object.Value
	// pausing is the run's pause, which Pause asks for and the run's
	// workers share; paused is set once Run returned ErrPaused, with
	// next the index of the top-level statement the run continues with
	// and nextLine its line. from is where Run starts: the pause point
	// of a resumed run, 0 otherwise. See pause.go.
	pausing  *pauser
	paused   bool
	next     int
	nextLine int
	from     int
	// dbg is the debugger, once Debug switched it on; dbgTop the top-level
	// frame it shows, while Run runs. console, consoleOut and source are
	// what a debugger the script switches on with require "debug" talks
	// on, and lists; see SetConsole.
	dbg        *Debugger
	dbgTop     *dbgFrame
	console    io.Reader
	consoleOut io.Writer
	source     string
}

// Last returns the value of the script's last top-level expression, once
// Run returned without an error; nil before.
func (in *Interp) Last() object.Value { return object.OrNil(in.last) }

// Const returns the top-level constant name the script or the host
// defined.
func (in *Interp) Const(name string) (object.Value, bool) {
	v, ok := in.consts[name]
	return v, ok
}

// File is the script's path, as Run was given it; "" before Run.
func (in *Interp) File() string { return in.file }

// Required implements object.Context.
func (in *Interp) Required(name string) bool { return in.loaded[name] }

// SetConst defines a top-level constant before the script runs: a module
// the host gives it.
func (in *Interp) SetConst(name string, v object.Value) {
	in.consts[name] = v
	in.changedTop()
}

// ErrStopped ends a run that Stop asked to end. It is not an exception, so
// no rescue catches it.
var ErrStopped = errors.New("the script was stopped")

// Stop ends the run, and the run of every worker it started: each stops
// at its next loop pass, method call or block call with ErrStopped.
func (in *Interp) Stop() { in.stop.stop() }

// stopped returns ErrStopped once Stop was called.
func (in *Interp) stopped() error {
	if in.stop.flag.Load() {
		return ErrStopped
	}
	return nil
}

// stopper is a run's stop: a flag the loops read, and channels that wake
// whatever awaits a promise. Stop closes them all. A waiter selects on the
// one its promise's id picks: a select locks every channel it waits on, so
// one channel for the whole run is a lock every waiter takes.
type stopper struct {
	flag atomic.Bool
	once sync.Once
	chs  [shards]chan struct{}
}

func newStopper() *stopper {
	s := &stopper{}
	for i := range s.chs {
		s.chs[i] = make(chan struct{})
	}
	return s
}

func (s *stopper) stop() {
	s.flag.Store(true)
	s.once.Do(func() {
		for _, ch := range s.chs {
			close(ch)
		}
	})
}

// ch returns the channel that wakes the waiters of promise id.
func (s *stopper) ch(id int64) <-chan struct{} { return s.chs[shardOf(id)] }

// New makes an interpreter writing to stdout and stderr.
func New(stdout, stderr io.Writer) *Interp {
	installOnce.Do(installStdlib)
	mainClass := object.NewClass("Object", object.ObjectClass)
	mainClass.Digest = "main"
	in := &Interp{
		stdout:    stdout,
		stderr:    stderr,
		outMu:     &sync.Mutex{},
		mainClass: mainClass,
		main:      &object.Instance{Cls: mainClass},
		top:       NewEnv(nil),
		consts:    map[string]object.Value{},
		proto:     protogen.NewRegistry(),
		promises:  newPromises(),
		code:      &code{},
		stop:      newStopper(),
		pausing:   newPauser(),
		exits:     &exitHandlers{},
		states:    &libStates{m: map[string]any{}},
	}
	in.rng = object.NewRandom(object.NewSeed())
	in.promises.calls.pause = in.pausing
	return in
}

// Rand implements object.Context.
func (in *Interp) Rand() *object.Random { return in.rng }

// HTTPClient is the client the network libraries send their requests
// with, nil when the host gave none; a library reads it from its
// Context.
func (in *Interp) HTTPClient() *http.Client { return in.httpClient }

// SetHTTPClient gives the program the client its network libraries send
// with. Call it before Run.
func (in *Interp) SetHTTPClient(c *http.Client) { in.httpClient = c }

// HeaderSecrets is what the host replaces the names of its secrets with
// in the value of a request's header, nil when the host gave none;
// simple/http reads it from its Context.
func (in *Interp) HeaderSecrets() func(host, value string) (string, error) { return in.headerSecrets }

// SetHeaderSecrets gives the program what simple/http replaces the names
// of the host's secrets with. Call it before Run.
func (in *Interp) SetHeaderSecrets(interpolate func(host, value string) (string, error)) {
	in.headerSecrets = interpolate
}

// Done is closed when the run is stopped, so that a request in flight is
// cancelled with it.
func (in *Interp) Done() <-chan struct{} { return in.stop.chs[0] }

var installOnce sync.Once

// Run evaluates a program and returns the error that ended it: a raised
// exception, or nil.
func (in *Interp) Run(file string, prog *syntax.Program) error {
	in.file = file
	fr := in.topFrame()
	if in.paused {
		// A run that paused goes on where it paused when it is run again:
		// its host did not want the dump, or could not have one.
		in.paused = false
		in.goOnPaused()
		in.from, in.resumed, in.frozen = in.next, in.frozen, nil
		if in.dbgTop != nil {
			fr = in.dbgTop.fr
		}
	}
	if len(in.resumed) > 0 {
		// A run that resumes inside a statement has the top level's
		// frame from its dump.
		fr = in.resumed[0].fr
	}
	in.dbgTop = &dbgFrame{name: "<main>", env: in.top, fr: fr}
	if in.dbg != nil {
		in.dbg.stack = []*dbgFrame{in.dbgTop}
	}
	var v object.Value = object.Nil
	p, err := in.program(file, prog)
	if err == nil && (in.wakeCalls != nil || in.wakeWorkers != nil) {
		// A resumed run: the calls async had started go on with it.
		err = in.wake()
	}
	for i := in.from; err == nil && i < len(prog.Body); i++ {
		inside := len(in.resumed) > 0
		if in.pausing.flag.Load() {
			// Between two statements; or, for a run that resumed inside
			// one and has not gone on yet, where it was.
			in.paused, in.next, in.nextLine = true, i, prog.Body[i].Line()
			if in.frozen, in.resumed = in.resumed, nil; inside {
				in.nextLine = in.frozen[len(in.frozen)-1].line()
			}
			return ErrPaused
		}
		if in.dbg != nil && !inside {
			if err = in.dbg.line(prog.Body[i].Line(), in.top, fr); err != nil {
				break
			}
		}
		in.pausable = true
		if inside {
			v, err = in.goOn()
		} else {
			v, err = in.runList(p.unit, p.statements[i], in.top, fr)
		}
		in.pausable = false
		if errors.Is(err, ErrPaused) {
			// Inside the statement: run froze the activations.
			in.paused, in.next, in.nextLine = true, i, in.frozen[len(in.frozen)-1].line()
			return ErrPaused
		}
	}
	if err == nil {
		in.last = v
	}
	// A run ends when every call async started has: a clean one reports
	// a failure nobody awaited on standard error, one that raised keeps
	// its error, and waits so that no worker is still running, or still
	// registering an at_exit block, when the handlers run.
	if err == nil {
		err = in.waitStarted()
	} else if !errors.Is(err, ErrStopped) {
		if werr := in.waitStarted(); errors.Is(werr, ErrStopped) {
			return werr
		}
	}
	if c, ok := err.(*control); ok {
		err = nil
		if c.kind != ctrlReturn {
			err = in.topLevelJump(c)
		}
	}
	// A run stopped from outside ends at once; any other runs the blocks
	// at_exit registered.
	if errors.Is(err, ErrStopped) {
		return err
	}
	return in.runExitHandlers(err)
}

// Finish runs the blocks at_exit registered since the script ended, by a
// call the host made or a line the console read, and returns the error
// they end with: what a host that drives the program after Run calls when
// it is done with it.
func (in *Interp) Finish() error { return in.runExitHandlers(nil) }

// topLevelJump is the error of a break, next or redo that reached the top
// level: a LocalJumpError at its line.
func (in *Interp) topLevelJump(c *control) error {
	return in.raise(object.LocalJumpError, c.line, "%s from the top level", c.kind)
}

// topFrame is the frame the top-level statements run in.
func (in *Interp) topFrame() *Frame {
	return &Frame{Self: object.InstanceValue(in.main), DefTarget: in.mainClass}
}

// Write writes to standard output, or to standard error when stderr is set.
func (in *Interp) Write(stderr bool, s string) error {
	in.outMu.Lock()
	defer in.outMu.Unlock()
	w := in.stdout
	if stderr {
		w = in.stderr
	}
	_, err := io.WriteString(w, s)
	return err
}

// FormatError renders an error the way the cameo binary reports it: the
// script, the line, the message and the exception class.
func (in *Interp) FormatError(err error) string {
	if exc, ok := err.(*object.Exception); ok {
		where := in.file
		if exc.Line > 0 {
			file := exc.File
			if file == "" {
				file = in.file
			}
			where = fmt.Sprintf("%s:%d", file, exc.Line)
		}
		return fmt.Sprintf("%s: %s (%s)", where, exc.Message, exc.Cls.QualifiedName())
	}
	return err.Error()
}

// exitHandlers are the blocks at_exit registered, in registration order.
// Workers register on the main interpreter's list.
type exitHandlers struct {
	mu     sync.Mutex
	blocks []object.Value
}

func (h *exitHandlers) push(block object.Value) {
	h.mu.Lock()
	h.blocks = append(h.blocks, block)
	h.mu.Unlock()
}

// all returns the blocks registered, the first first.
func (h *exitHandlers) all() []object.Value {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]object.Value{}, h.blocks...)
}

// pop removes and returns the last block registered, and false when there
// is none.
func (h *exitHandlers) pop() (object.Value, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.blocks) == 0 {
		return object.Value{}, false
	}
	block := h.blocks[len(h.blocks)-1]
	h.blocks = h.blocks[:len(h.blocks)-1]
	return block, true
}

// AtExit implements object.Context.
func (in *Interp) AtExit(block object.Value) { in.exits.push(block) }

// AllowIO lets the script do I/O: each of what is a kind of I/O,
// "network", "file" or "popen", "all" for every kind, or a library's
// require path; see object.Context.IOAllowed. Nothing is allowed unless
// AllowIO said so. Call it before Run.
func (in *Interp) AllowIO(what ...string) {
	if in.allowIO == nil {
		in.allowIO = map[string]bool{}
	}
	for _, w := range what {
		in.allowIO[w] = true
	}
}

// IOAllowed implements object.Context: the library is allowed by name,
// by its kind of I/O (lib.IOKinds), or because every kind is. File I/O
// needs a file system too (SetFileSystem): allowing it gives none.
func (in *Interp) IOAllowed(library string) bool {
	kind := lib.IOKinds[library]
	if kind == "" {
		kind = library
	}
	if kind == "file" && in.fsys == nil {
		return false
	}
	return in.allowIO["all"] || in.allowIO[library] || in.allowIO[kind]
}

// SetFileSystem gives the script fsys to read and write files in, with
// relative paths starting at dir, an absolute path in fsys ("" for its
// root). It does so only where AllowIO allows file I/O too. Call it before Run.
func (in *Interp) SetFileSystem(fsys afero.Fs, dir string) {
	if dir == "" {
		dir = "/"
	}
	in.fsys, in.fsDir = fsys, dir
}

// FileSystem implements object.Context.
func (in *Interp) FileSystem() (afero.Fs, string) { return in.fsys, in.fsDir }

// runExitHandlers runs the blocks at_exit registered, the last first, once
// the script ended with err, and returns the error the run ends with. The
// rules are Ruby's: a handler registered while they run goes next; a
// handler's exit sets the status, and the script's own exception is still
// reported; a handler's other exception is written to standard error, the
// handlers after it still run, and a run that would otherwise have ended
// cleanly, or by exit, ends with status 1.
func (in *Interp) runExitHandlers(err error) error {
	for {
		block, ok := in.exits.pop()
		if !ok {
			return err
		}
		_, herr := in.Yield(block)
		if herr == nil {
			continue
		}
		if c, ok := herr.(*control); ok {
			herr = in.topLevelJump(c)
		}
		exc, ok := herr.(*object.Exception)
		if !ok {
			return herr
		}
		if exc.Cls.IsA(object.SystemExit) {
			if scriptExc, ok := err.(*object.Exception); ok && !scriptExc.Cls.IsA(object.SystemExit) {
				if werr := in.Write(true, in.FormatError(scriptExc)+"\n"); werr != nil {
					return werr
				}
			}
			err = exc
			continue
		}
		if werr := in.Write(true, in.FormatError(exc)+"\n"); werr != nil {
			return werr
		}
		if scriptExc, ok := err.(*object.Exception); err == nil || ok && scriptExc.Cls.IsA(object.SystemExit) {
			err = object.NewSystemExit(1, "exit")
		}
	}
}

// libStates are the Go values libraries keep for a run, shared with the
// workers.
type libStates struct {
	mu sync.Mutex
	m  map[string]any
}

// State implements object.Context.
func (in *Interp) State(name string, init func() any) any {
	in.states.mu.Lock()
	defer in.states.mu.Unlock()
	v, ok := in.states.m[name]
	if !ok {
		v = init()
		in.states.m[name] = v
	}
	return v
}
