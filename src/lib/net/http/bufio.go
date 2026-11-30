package http

import (
	"bufio"
	"bytes"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/cameo-lang/cameo/src/object"
	"github.com/cameo-lang/cameo/src/stdlib"
)

// bufferedIO is Net::BufferedIO: what Ruby's Net::HTTP reads a response
// from, here over any object that answers read, such as a StringIO.
var bufferedIO = object.NewClass("BufferedIO", object.ObjectClass)

// statusLine is a response's first line, as Ruby's read_status_line reads
// it.
var statusLine = regexp.MustCompile(`(?i)\AHTTP(?:/(\d+\.\d+))?\s+(\d\d\d)(?:\s+(.*))?\z`)

// bufferState is what a Net::BufferedIO holds: the bytes its IO gave,
// read once when it was made, and how far they were read. It is shared by
// every copy of the instance, as a socket is: what one reads, the next
// does not read again.
type bufferState struct {
	io     object.Value
	data   []byte
	pos    int
	closed bool
	kw     map[string]object.Value
}

// bufferOf is the state of a Net::BufferedIO.
func bufferOf(ctx object.Context, v object.Value) (*bufferState, error) {
	if inst, ok := v.AsInstance(); ok {
		if b, ok := inst.Message.(*bufferState); ok {
			return b, nil
		}
	}
	return nil, ctx.Raise(object.TypeError, "expected a Net::BufferedIO, not %s", stdlib.KindName(v))
}

// readLine reads a line without its line break, false at the end.
func (b *bufferState) readLine() (string, bool) {
	if b.pos >= len(b.data) {
		return "", false
	}
	rest := b.data[b.pos:]
	i := bytes.IndexByte(rest, '\n')
	if i < 0 {
		b.pos = len(b.data)
		return strings.TrimSuffix(string(rest), "\r"), true
	}
	b.pos += i + 1
	return strings.TrimSuffix(string(rest[:i]), "\r"), true
}

// body reads a response's body after its headers: chunked, or as long as
// its Content-Length, or the rest.
func (b *bufferState) body(h *headers) []byte {
	rest := b.data[b.pos:]
	if te, _ := h.Get("transfer-encoding"); strings.EqualFold(strings.TrimSpace(te), "chunked") {
		r := bufio.NewReader(bytes.NewReader(rest))
		var out bytes.Buffer
		read := 0
		for {
			line, err := r.ReadString('\n')
			read += len(line)
			size, perr := strconv.ParseInt(strings.TrimSpace(strings.SplitN(line, ";", 2)[0]), 16, 64)
			if err != nil || perr != nil || size == 0 {
				break
			}
			chunk := make([]byte, size)
			n, _ := io.ReadFull(r, chunk)
			read += n
			out.Write(chunk[:n])
			crlf, _ := r.ReadString('\n')
			read += len(crlf)
		}
		b.pos += read
		return out.Bytes()
	}
	if cl, ok := h.Get("content-length"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(cl)); err == nil && n <= len(rest) {
			b.pos += n
			return rest[:n]
		}
	}
	b.pos = len(b.data)
	return rest
}

// installBufferedIO defines Net::BufferedIO and Net::HTTP.socket_type.
func installBufferedIO() {
	c := bufferedIO
	c.Lexical = netModule
	netModule.Consts["BufferedIO"] = object.ClassValue(c)
	httpClass.DefineSingleton("socket_type", 0, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		return object.ClassValue(bufferedIO), nil
	})
	// new(io, read_timeout: 60, write_timeout: 60, continue_timeout: nil,
	// debug_output: nil).
	c.DefineSingleton("new", -1, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
		if len(a) != 1 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1")
		}
		data, err := ctx.Call(a[0], "read")
		if err != nil {
			return object.Value{}, err
		}
		b := &bufferState{io: a[0], kw: map[string]object.Value{"read_timeout": object.Int(60), "write_timeout": object.Int(60), "continue_timeout": object.Nil, "debug_output": object.Nil}}
		if !data.IsNil() {
			b.data = []byte(data.Str())
		}
		if kw != nil {
			for i, k := range kw.Keys() {
				name, _ := k.AsFieldName()
				if _, ok := b.kw[name]; !ok {
					return object.Value{}, ctx.Raise(object.ArgumentError, "unknown keyword: :%s", name)
				}
				b.kw[name] = kw.Values()[i]
			}
		}
		return object.InstanceValue(&object.Instance{Cls: self.Cls(), Message: b}), nil
	})
	def := func(name string, arity int, f func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error)) {
		c.Define(name, arity, func(ctx object.Context, self object.Value, a []object.Value, kw *object.Map, block object.Value) (object.Value, error) {
			b, err := bufferOf(ctx, self)
			if err != nil {
				return object.Value{}, err
			}
			return f(ctx, b, a)
		})
	}
	def("io", 0, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) { return b.io, nil })
	for _, name := range []string{"read_timeout", "write_timeout", "continue_timeout", "debug_output"} {
		name := name
		def(name, 0, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
			return b.kw[name], nil
		})
	}
	def("closed?", 0, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		return object.Bool(b.closed), nil
	})
	def("close", 0, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		b.closed = true
		return object.Nil, nil
	})
	def("eof?", 0, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		return object.Bool(b.pos >= len(b.data)), nil
	})
	eof := func(ctx object.Context) error { return ctx.Raise(object.EOFError, "end of file reached") }
	def("read", -1, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		if len(a) < 1 || len(a) > 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1..2")
		}
		n, err := stdlib.WantInt(ctx, a[0], "")
		if err != nil {
			return object.Value{}, err
		}
		if b.pos+int(n) > len(b.data) {
			b.pos = len(b.data)
			return object.Value{}, eof(ctx)
		}
		out := b.data[b.pos : b.pos+int(n)]
		b.pos += int(n)
		return bodyString(out, ""), nil
	})
	def("read_all", -1, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		out := b.data[b.pos:]
		b.pos = len(b.data)
		return bodyString(out, ""), nil
	})
	def("readuntil", -1, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		if len(a) < 1 || len(a) > 2 {
			return object.Value{}, stdlib.ArgError(ctx, len(a), "1..2")
		}
		term, err := stdlib.WantString(ctx, a[0])
		if err != nil {
			return object.Value{}, err
		}
		rest := b.data[b.pos:]
		i := bytes.Index(rest, []byte(term))
		if i < 0 {
			if len(a) == 2 && a[1].Truthy() {
				b.pos = len(b.data)
				return bodyString(rest, ""), nil
			}
			b.pos = len(b.data)
			return object.Value{}, eof(ctx)
		}
		b.pos += i + len(term)
		return bodyString(rest[:i+len(term)], ""), nil
	})
	def("readline", 0, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		line, ok := b.readLine()
		if !ok {
			return object.Value{}, eof(ctx)
		}
		return utf8String(line), nil
	})
	write := func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		n := 0
		for _, s := range a {
			str, err := ctx.ToS(s)
			if err != nil {
				return object.Value{}, err
			}
			if _, err := ctx.Call(b.io, "write", utf8String(str)); err != nil {
				return object.Value{}, err
			}
			n += len(str)
		}
		return object.Int(int64(n)), nil
	}
	def("write", -1, write)
	def("<<", -1, write)
	def("writeline", 1, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		s, err := ctx.ToS(a[0])
		if err != nil {
			return object.Value{}, err
		}
		return write(ctx, b, []object.Value{utf8String(s + "\r\n")})
	})
	def("inspect", 0, func(ctx object.Context, b *bufferState, a []object.Value) (object.Value, error) {
		return utf8String("#<Net::BufferedIO io=" + b.io.Class().QualifiedName() + ">"), nil
	})
}
