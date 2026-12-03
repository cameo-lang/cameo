# The libraries a script may require

These are built in; `require` returns true and they follow Ruby 3.4.1:

`abbrev`, `base64`, `benchmark`, `bigdecimal`, `cgi`, `csv`, `date`,
`delegate`, `digest`, `forwardable`, `getoptlong`, `ipaddr`, `json`,
`logger`, `matrix`, `openssl` (digests and HMAC), `optparse`, `pathname`,
`pp`, `prime`, `securerandom`, `set`, `shellwords`, `singleton`,
`stringio`, `strscan`, `time`, `tsort`, `unicode_normalize`, `uri` and
`zlib`.

Any other `require` raises `LoadError`, as do `require_relative` and
`load`: a script is one file.

- `simple/http` is the short way to an HTTP API: `Simple::HTTP.new(base_url:
  url).checked_get("/path")` returns the content, JSON parsed, and raises
  for a status that is not 2xx; a Hash body goes as JSON. A host may
  allow it (`AllowIO("simple/http")`) without allowing `net/http`.
- `cobra` is a command line: a class of `Cobra::CLI` whose `cmd_`
  methods are the commands. Positional parameters are the arguments,
  keywords the flags (`false` a switch, a list a flag that repeats, no
  default a required flag), and `run(ARGV)` calls the method.
  `self.describe(c)` adds help texts and allowed values; a flag given on
  the command line reaches its method as a String.

  ```ruby
  require "cobra"

  class Todo < Cobra::CLI
    def self.describe(c) = c.command("add") { |add| add.short("Add an item") }
    def cmd_add(text, tag: [], urgent: false) = puts("#{text} #{tag} #{urgent}")
  end

  Todo.run(["add", "milk", "--tag", "food"])   # milk ["food"] false
  ```
- `net/http` is there only once required, and `require "net/http"`
  raises `LoadError` unless the host allows network I/O; a request also
  needs the HTTP client the host gives, and raises `SocketError` without
  one. A connection, a request and a response are values: a setter
  that is not an assignment returns the copy (`req = req.basic_auth(u, p)`).
- `StringIO`, `StringScanner` and `Logger` are handles: a value whose
  calls advance the thing it names, which every holder sees, and which
  cannot be copied, passed to `async` or stored in a field.
- Libraries whose work is the file system, processes, threads or
  metaprogramming (`fileutils`, `open3`, `socket`, `timeout`, `ostruct`,
  `yaml`, `erb`, …) are left out.

The full table, with what is planned and why each library is in or out,
is https://github.com/cameo-lang/cameo/blob/main/doc/stdlib.md.
