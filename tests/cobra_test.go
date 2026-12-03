package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameo-lang/cameo/src/assert"
	"github.com/cameo-lang/cameo/src/cameo"
	"github.com/cameo-lang/cameo/src/cameoio"
	"github.com/cameo-lang/cameo/src/lib/cobra"
	spf13 "github.com/spf13/cobra"
)

const cobraTodo = `
require "cobra"

def cli = Cobra.command("todo") do |c|
  c = c.short("Keep a list")
       .bool("json", "print the result as JSON", persistent: true)
  c = c.command("add") do |add|
    add.short("Add an item")
       .example("  todo add milk --note 'two litres'\n  todo add milk --tag food --note-file -\n  todo add milk --note-file=note.md")
       .args("TEXT", "the item")
       .strings("tag", "a tag for the item")
       .text("note", "a note on the item")
  end
  c = c.command("list") do |list|
    list.short("List the items")
        .example("  todo list --state done\n  todo list --json")
        .string("state", "which items", default: "open", enum: %w[open done])
  end
  c.command("close") do |close|
    close.short("Close items")
         .args("ID...", "the items")
         .string("reason", "why; done when it is", enum: %w[done dropped], required: true)
         .strings("tag", "tags to add")
  end
end

def main(argv)
  cmd = Cobra.parse(cli, argv)
  return if cmd.nil?
  puts JSON.generate({command: cmd.command, args: cmd.args, flags: cmd.flags})
end
`

// load loads the todo script with ext/cobra given opts.
func loadCobra(t *testing.T, opts cobra.Options, extra string) (*cameo.Program, *strings.Builder) {
	t.Helper()
	var out, errs strings.Builder
	prog, err := cameo.LoadFromString("todo.cameo", cobraTodo+extra, cameoio.Streams(&out, &errs))
	assert.NoError(t, err)
	prog.Cobra(opts)
	return prog, &out
}

// run runs main with argv and returns what it printed.
func runCobra(t *testing.T, opts cobra.Options, argv ...string) (string, error) {
	t.Helper()
	prog, out := loadCobra(t, opts, "")
	_, err := prog.Call(nil, "main", argv)
	return out.String(), err
}

func parsedJSON(t *testing.T, out string) map[string]any {
	t.Helper()
	var got map[string]any
	assert.NoError(t, json.Unmarshal([]byte(out), &got), "%s", out)
	return got
}

func TestParseGivesTheCommandItsArgumentsAndEveryFlag(t *testing.T) {
	out, err := runCobra(t, cobra.Options{}, "add", "milk", "--tag", "a", "--tag", "b", "--json")
	assert.NoError(t, err)
	assert.Equals(t, parsedJSON(t, out), map[string]any{
		"command": "add", "args": []any{"milk"},
		"flags": map[string]any{"json": true, "tag": []any{"a", "b"}, "note": nil},
	})

	out, err = runCobra(t, cobra.Options{}, "list")
	assert.NoError(t, err)
	assert.Equals(t, parsedJSON(t, out)["flags"], map[string]any{"json": false, "state": "open"})
}

func TestParseRefusesWhatTheCommandLineDoesNotTake(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{"remove"}, `unknown command "remove"`},
		{[]string{"list", "--colour", "red"}, "unknown flag: --colour"},
		{[]string{"list", "--state", "some"}, `--state "some": give open or done`},
		{[]string{"add"}, "accepts 1 arg(s)"},
		{[]string{"close"}, "requires at least 1 arg"},
		{[]string{"close", "a"}, `required flag(s) "reason" not set`},
		{[]string{"add", "x", "--note-file", "n.md"}, "unknown flag: --note-file"},
	} {
		_, err := runCobra(t, cobra.Options{}, c.argv...)
		assert.Error(t, err, c.want, "%v: want %q, got %v", c.argv, c.want, err)
		assert.Error(t, err, "UsageError", "%v: raises CobraHost::UsageError", c.argv)
	}
}

func TestParsePrintsTheHelpItAskedFor(t *testing.T) {
	out, err := runCobra(t, cobra.Options{Name: "todo-cli"})
	assert.NoError(t, err)
	assert.Contains(t, out, "Keep a list")
	assert.Contains(t, out, "todo-cli [command]")
	assert.Contains(t, out, "--json")
	assert.True(t, !strings.Contains(out, "completion"), "no completion command: %s", out)

	out, err = runCobra(t, cobra.Options{}, "close", "--help")
	assert.NoError(t, err)
	assert.Contains(t, out, "todo close ID...")
	assert.Contains(t, out, "--reason string")
	assert.Contains(t, out, "(done, dropped)")
}

// A script writes its examples with its own name for the command line: a
// host that names it otherwise shows them under that name.
func TestTheExamplesNameTheCommandLineAsTheHostDoes(t *testing.T) {
	out, err := runCobra(t, cobra.Options{}, "list", "--help")
	assert.NoError(t, err)
	assert.Contains(t, out, "  todo list --state done\n  todo list --json")

	out, err = runCobra(t, cobra.Options{Name: "app todo"}, "list", "--help")
	assert.NoError(t, err)
	assert.Contains(t, out, "  app todo list --state done\n  app todo list --json")
}

// usage is the first usage line of a help text.
func usageLine(t *testing.T, help string) string {
	t.Helper()
	_, rest, ok := strings.Cut(help, "Usage:\n")
	assert.True(t, ok, "a help text has a usage: %s", help)
	line, _, _ := strings.Cut(rest, "\n")
	return strings.TrimSpace(line)
}

// help is what s prints for argv, which asks for help.
func helpText(t *testing.T, s cobra.Spec, opts cobra.Options, argv ...string) string {
	t.Helper()
	_, out, err := s.Parse(argv, opts)
	assert.NoError(t, err)
	return out
}

// A host names the command line by several words when it runs it as a
// command of its own: the help, the usage lines and the errors show all of
// them, and a command is still named by its own path.
func TestTheRootTakesANameOfSeveralWords(t *testing.T) {
	opts := cobra.Options{Name: "app todo"}
	out, err := runCobra(t, opts)
	assert.NoError(t, err)
	assert.Equals(t, usageLine(t, out), "app todo [flags]")
	assert.Contains(t, out, "\n  app todo [command]\n")
	assert.Contains(t, out, `Use "app todo [command] --help"`)

	out, err = runCobra(t, opts, "close", "--help")
	assert.NoError(t, err)
	assert.Equals(t, usageLine(t, out), "app todo close ID... [flags]")

	out, err = runCobra(t, opts, "list", "--help")
	assert.NoError(t, err)
	assert.Equals(t, usageLine(t, out), "app todo list [flags]")

	out, err = runCobra(t, opts, "list")
	assert.NoError(t, err)
	assert.Equals(t, parsedJSON(t, out)["command"], "list")

	_, err = runCobra(t, opts, "remove")
	assert.Error(t, err, `unknown command "remove" for "app todo"`)

	// A root that takes arguments shows them after its whole name.
	single := cobra.Spec{Use: "todo", Short: "Show an item", Args: "ID"}
	assert.Equals(t, usageLine(t, helpText(t, single, opts, "--help")), "app todo ID [flags]")
	assert.Equals(t, usageLine(t, helpText(t, single, cobra.Options{Name: "todo-cli"}, "--help")), "todo-cli ID [flags]")
	assert.Equals(t, usageLine(t, helpText(t, single, cobra.Options{}, "--help")), "todo ID [flags]")
	got, _, err := single.Parse([]string{"7"}, opts)
	assert.NoError(t, err)
	assert.Equals(t, got.Command, "")
	assert.Equals(t, got.Args, []string{"7"})
}

// Spaces around and between the words of a name are not part of it.
func TestTheRootsNameIsReadWithoutStraySpaces(t *testing.T) {
	out, err := runCobra(t, cobra.Options{Name: "todo-cli "})
	assert.NoError(t, err)
	assert.Equals(t, usageLine(t, out), "todo-cli [flags]")
	assert.Contains(t, out, "\n  todo-cli [command]\n")

	out, err = runCobra(t, cobra.Options{Name: " app  todo "}, "list", "--help")
	assert.NoError(t, err)
	assert.Equals(t, usageLine(t, out), "app todo list [flags]")
	assert.Contains(t, out, "  app todo list --state done\n")

	out, err = runCobra(t, cobra.Options{Name: "  "})
	assert.NoError(t, err)
	assert.Equals(t, usageLine(t, out), "todo [flags]")
}

// An example line is the script's name and its arguments: the name is
// replaced where it is the line's whole first word, and no other line
// changes.
func TestOnlyAnExampleLineThatStartsWithTheNameIsRenamed(t *testing.T) {
	s := cobra.Spec{Use: "todo", Example: strings.Join([]string{
		"  todo list",
		"\ttodo\tlist --json",
		"  todo",
		"  todos list",
		"  $ todo list",
		"  List the items with todo list.",
	}, "\n")}
	out := helpText(t, s, cobra.Options{Name: "app todo"}, "--help")
	assert.Contains(t, out, strings.Join([]string{
		"  app todo list",
		"\tapp todo\tlist --json",
		"  app todo",
		"  todos list",
		"  $ todo list",
		"  List the items with todo list.",
	}, "\n")+"\n")
}

// A host that reads no files has no --NAME-file flags, so its help shows
// no example that uses one.
func TestTheExamplesLeaveOutTheFileFlagsTheHostDoesNotTake(t *testing.T) {
	out, err := runCobra(t, cobra.Options{Files: true}, "add", "--help")
	assert.NoError(t, err)
	assert.Contains(t, out, "Examples:\n  todo add milk --note 'two litres'\n  todo add milk --tag food --note-file -\n  todo add milk --note-file=note.md\n")

	out, err = runCobra(t, cobra.Options{}, "add", "--help")
	assert.NoError(t, err)
	assert.Contains(t, out, "Examples:\n  todo add milk --note 'two litres'\n\n")
	assert.True(t, !strings.Contains(out, "--note-file"), "no example with a flag the command does not take: %s", out)

	// Every line left out leaves no Examples section, in a parent's help
	// too; a flag the script declares itself stays.
	s := cobra.Spec{Use: "todo", Example: "  todo add milk --note-file -", Commands: []cobra.Spec{
		{Use: "add", Args: "TEXT", Example: "  todo add milk --note-file -", Flags: []cobra.Flag{{Type: "text", Name: "note"}}},
		{Use: "import", Example: "  todo import --from-file items.txt", Flags: []cobra.Flag{{Type: "string", Name: "from-file"}}},
	}}
	assert.True(t, !strings.Contains(helpText(t, s, cobra.Options{}, "--help"), "Examples:"), "the root has no example left")
	assert.True(t, !strings.Contains(helpText(t, s, cobra.Options{}, "add", "--help"), "Examples:"), "add has no example left")
	assert.Contains(t, helpText(t, s, cobra.Options{}, "import", "--help"), "Examples:\n  todo import --from-file items.txt\n")
	assert.Contains(t, helpText(t, s, cobra.Options{Files: true}, "--help"), "Examples:\n  todo add milk --note-file -\n")
}

// A host adds the command line to a command of its own: a command's path
// starts below the command line's root, not below the host's.
func TestACommandIsNamedBelowTheRootWhenAHostNestsTheTree(t *testing.T) {
	var got cobra.Parsed
	parent := &spf13.Command{Use: "app"}
	parent.AddCommand(cobraSpec(t).Cobra(cobra.Options{Name: "items"}, func(_ *spf13.Command, p cobra.Parsed) error {
		got = p
		return nil
	}))
	parent.SetArgs([]string{"items", "close", "a", "--reason", "done"})
	assert.NoError(t, parent.Execute())
	assert.Equals(t, got.Command, "close")
	assert.Equals(t, got.Argv(), []string{"close", "a", "--reason", "done"})
}

func TestATextFlagReadsAFileWhenTheHostLetsIt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "note.md")
	assert.NoError(t, os.WriteFile(file, []byte("from the file\n"), 0o644))
	out, err := runCobra(t, cobra.Options{Files: true}, "add", "x", "--note-file", file)
	assert.NoError(t, err)
	assert.Equals(t, parsedJSON(t, out)["flags"].(map[string]any)["note"], "from the file\n")

	out, err = runCobra(t, cobra.Options{Files: true, Stdin: strings.NewReader("from stdin")}, "add", "x", "--note-file", "-")
	assert.NoError(t, err)
	assert.Equals(t, parsedJSON(t, out)["flags"].(map[string]any)["note"], "from stdin")

	_, err = runCobra(t, cobra.Options{Files: true}, "add", "x", "--note", "n", "--note-file", file)
	assert.Error(t, err, "none of the others can be")
}

func cobraSpec(t *testing.T) cobra.Spec {
	t.Helper()
	prog, _ := loadCobra(t, cobra.Options{}, "\nmain([])\n")
	s, err := prog.CommandLine()
	assert.NoError(t, err)
	return s
}

func TestCommandLineIsTheOneTheScriptDeclares(t *testing.T) {
	s := cobraSpec(t)
	assert.Equals(t, s.Use, "todo")
	assert.Equals(t, len(s.Commands), 3)
	assert.Equals(t, s.Commands[2].Args, "ID...")
	assert.Equals(t, s.Commands[2].Flags[0], cobra.Flag{Type: "string", Name: "reason", Desc: "why; done when it is", Enum: []string{"done", "dropped"}, Required: true})
}

// A tool made with cobratool runs Spec.Cobra and gives the script what
// cobra read, as a command line.
func TestTheCommandTreeGivesACommandLineTheScriptReadsAgain(t *testing.T) {
	var got cobra.Parsed
	root := cobraSpec(t).Cobra(cobra.Options{}, func(_ *spf13.Command, p cobra.Parsed) error {
		got = p
		return nil
	})
	root.SetArgs([]string{"close", "a", "b", "--reason", "done", "--tag", "x", "--json"})
	assert.NoError(t, root.Execute())
	assert.Equals(t, got.Command, "close")
	argv := got.Argv()
	assert.Equals(t, argv, []string{"close", "a", "b", "--json", "--reason", "done", "--tag", "x"})

	out, err := runCobra(t, cobra.Options{}, argv...)
	assert.NoError(t, err)
	assert.Equals(t, parsedJSON(t, out), map[string]any{
		"command": "close", "args": []any{"a", "b"},
		"flags": map[string]any{"json": true, "reason": "done", "tag": []any{"x"}},
	})
}

const todoClass = `
require "cobra"

LIMIT = 10

class Todo < Cobra::CLI
  def self.describe(c)
    c = c.short("Keep a list").bool("json", "print JSON", persistent: true)
    c.command("list") { |list| list.short("List the items").string("state", "which items", enum: %w[open done]) }
  end

  def cmd_add(text, tag: [], limit: LIMIT, urgent: false) = p([text, tag, limit, urgent])
  def cmd_list(state: "open") = p(state)
  def cmd_close_all(*ids, reason:) = p([ids, reason])
  def cmd_show(id, part = "all") = p([id, part])
end

Todo.run(ARGV)
`

func runClass(t *testing.T, argv ...string) (string, error) {
	t.Helper()
	return runClassOf(t, todoClass, argv...)
}

func runClassOf(t *testing.T, src string, argv ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	prog, err := cameo.LoadFromString("todo.cameo", src, cameoio.Streams(&out, &out))
	assert.NoError(t, err)
	prog.Args(argv)
	err = prog.Run()
	return out.String(), err
}

func TestACommandLineClassPassesArgumentsAndTheFlagsGivenToItsMethods(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{"add", "milk"}, `["milk", [], 10, false]`},
		{[]string{"add", "milk", "--tag", "a", "--limit", "3", "--urgent", "--json"}, `["milk", ["a"], "3", true]`},
		{[]string{"list"}, `"open"`},
		{[]string{"list", "--state", "done"}, `"done"`},
		{[]string{"close-all", "--reason", "done"}, `[[], "done"]`},
		{[]string{"close-all", "a", "b", "--reason", "done"}, `[["a", "b"], "done"]`},
		{[]string{"show", "7"}, `["7", "all"]`},
		{[]string{"show", "7", "body"}, `["7", "body"]`},
	} {
		out, err := runClass(t, c.argv...)
		assert.NoError(t, err)
		assert.Equals(t, out, c.want+"\n", "%v", c.argv)
	}
	for _, argv := range [][]string{{"add"}, {"close-all"}, {"show", "1", "2", "3"}, {"list", "--state", "some"}} {
		_, err := runClass(t, argv...)
		assert.Error(t, err, "UsageError", "%v", argv)
	}
}

func TestACommandLineClassShowsTheDefaultsItsMethodsDeclare(t *testing.T) {
	out, err := runClass(t, "add", "--help")
	assert.NoError(t, err)
	assert.Contains(t, out, "todo add TEXT [flags]")
	assert.Contains(t, out, `(default "10")`)
	assert.Contains(t, out, "--urgent")

	var buf strings.Builder
	prog, err := cameo.LoadFromString("todo.cameo", todoClass, cameoio.Streams(&buf, &buf))
	assert.NoError(t, err)
	s, err := prog.CommandLine()
	assert.NoError(t, err)
	assert.Equals(t, s.Use, "todo")
	assert.Equals(t, s.Commands[0].Use, "list")
	assert.Equals(t, s.Commands[0].Flags[0].Default, "open")
	assert.Equals(t, buf.String(), "")
}

// A default of the method outside the flag's enum is the method's to
// choose: only a value given on the command line is checked.
func TestACommandLineClassChecksTheEnumOfAFlagGivenAlone(t *testing.T) {
	src := `
require "cobra"
class Todo < Cobra::CLI
  def self.describe(c) = c.command("list") { |l| l.string("state", "which items", enum: %w[open done]) }
  def cmd_list(state: "all") = p(state)
end
Todo.run(ARGV)
`
	out, err := runClassOf(t, src, "list")
	assert.NoError(t, err)
	assert.Equals(t, out, "\"all\"\n")
	_, err = runClassOf(t, src, "list", "--state", "all")
	assert.Error(t, err, "UsageError")
}

// A cmd_ method is a command of the root: a subcommand describe declares
// below one has no method, and the class says so.
func TestACommandLineClassRefusesSubcommands(t *testing.T) {
	_, err := runClassOf(t, `
require "cobra"
class Two < Cobra::CLI
  def self.describe(c) = c.command("x") { |x| x.command("y") }
  def cmd_x = p(:x)
end
Two.run(["x", "y"])
`)
	assert.Error(t, err, "subcommands of x")
}
