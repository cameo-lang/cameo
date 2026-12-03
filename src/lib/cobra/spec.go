package cobra

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	spf13 "github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Spec is a command as cobra.cameo's Cobra.command builds it.
type Spec struct {
	Use        string
	Short      string
	Long       string
	Example    string
	Args       string // "ID": one, "ID...": one or more, "": none
	ArgsDesc   string
	Flags      []Flag
	Persistent []Flag
	Commands   []Spec
}

// Flag is a flag as Cobra::Command's string, strings, bool and text add
// it.
type Flag struct {
	Type     string // string, strings, bool or text
	Name     string
	Desc     string
	Default  string
	Enum     []string
	Required bool
}

// Options are what the host lets Cobra.parse do (cameo.Program.Cobra).
type Options struct {
	// Name is the command line's name, which its root has instead of the
	// spec's Use, as `critic issues` runs critic-issues' script. It is one
	// word or several; the spaces around and between them do not count.
	Name string
	// Files lets a text flag NAME take --NAME-file F, F's text, and stdin's
	// for "-". Without it the command line has no such flag, and its help
	// leaves out the example lines that use one.
	Files bool
	// Stdin is what --NAME-file - reads; os.Stdin when nil.
	Stdin io.Reader
}

// Parsed is a command line as Parse read it.
type Parsed struct {
	Command string // the command's path below the root Spec.Cobra returns, e.g. "list"
	Args    []string
	Flags   map[string]any // every flag of the command: a string or nil, a []string, a bool
	Given   []string       // the names of the flags given, sorted
}

// Argv is p as a command line that reads as p again: the command, its
// arguments, and the flags given, a text flag's text by --NAME.
func (p Parsed) Argv() []string {
	argv := append(strings.Fields(p.Command), p.Args...)
	for _, name := range p.Given {
		switch v := p.Flags[name].(type) {
		case string:
			argv = append(argv, "--"+name, v)
		case []string:
			for _, x := range v {
				argv = append(argv, "--"+name, x)
			}
		case bool:
			if v {
				argv = append(argv, "--"+name)
			} else {
				argv = append(argv, "--"+name+"=false")
			}
		}
	}
	return argv
}

// Parse reads argv as s declares it. It returns the help text instead
// when argv asks for help, and an error for a command line s does not
// take.
func (s Spec) Parse(argv []string, opts Options) (Parsed, string, error) {
	var got *Parsed
	root := s.Cobra(opts, func(_ *spf13.Command, p Parsed) error {
		got = &p
		return nil
	})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(argv)
	if err := root.Execute(); err != nil {
		return Parsed{}, "", err
	}
	if got == nil {
		return Parsed{}, out.String(), nil
	}
	return *got, "", nil
}

// Cobra is s as a cobra command tree whose commands call run with the
// command and what it read; a command with subcommands shows its help.
// Errors and usage are left to the caller to print.
func (s Spec) Cobra(opts Options, run func(*spf13.Command, Parsed) error) *spf13.Command {
	root := s.command(opts, nil, nil, run)
	if !opts.Files {
		absent := s.fileFlags()
		editExamples(root, func(line string) (string, bool) { return line, !usesFlag(line, absent) })
	}
	if words := strings.Fields(opts.Name); len(words) > 0 {
		name := strings.Join(words, " ")
		// cobra names a command by the first word of its Use, and prints
		// the display name in its place: the root's Use holds the first
		// word of a name of several words, "critic issues", and the
		// display name all of them.
		root.Use = strings.TrimSpace(words[0] + " " + s.Args)
		if len(words) > 1 {
			root.Annotations = map[string]string{spf13.CommandDisplayNameAnnotation: name}
		}
		renameExamples(root, s.Use, name)
	}
	root.SilenceErrors = true
	root.SilenceUsage = true
	root.CompletionOptions.DisableDefaultCmd = true
	return root
}

// renameExamples replaces the script's name for the command line by the
// host's in the examples of cmd and its subcommands. An example line is
// the name and its arguments: a line whose first word is not the script's
// name stays as it is.
func renameExamples(cmd *spf13.Command, script, host string) {
	editExamples(cmd, func(line string) (string, bool) {
		text := strings.TrimLeft(line, " \t")
		rest, ok := strings.CutPrefix(text, script)
		if next, _ := utf8.DecodeRuneInString(rest); !ok || (rest != "" && !unicode.IsSpace(next)) {
			return line, true
		}
		return line[:len(line)-len(text)] + host + rest, true
	})
}

// editExamples sets the example of cmd, and of each of its subcommands,
// to the lines edit keeps, each as edit returns it.
func editExamples(cmd *spf13.Command, edit func(line string) (string, bool)) {
	if cmd.Example != "" {
		var kept []string
		for _, line := range strings.Split(cmd.Example, "\n") {
			if line, ok := edit(line); ok {
				kept = append(kept, line)
			}
		}
		cmd.Example = strings.Join(kept, "\n")
	}
	for _, sub := range cmd.Commands() {
		editExamples(sub, edit)
	}
}

// fileFlag is the name of the flag that reads the text flag name from a
// file. A command line has it when Options.Files is set.
func fileFlag(name string) string {
	return name + "-file"
}

// fileFlags are the file flags of the text flags of s and its
// subcommands.
func (s Spec) fileFlags() []string {
	var out []string
	for _, f := range append(slices.Clone(s.Persistent), s.Flags...) {
		if f.Type == "text" {
			out = append(out, fileFlag(f.Name))
		}
	}
	for _, sub := range s.Commands {
		out = append(out, sub.fileFlags()...)
	}
	return out
}

// usesFlag is whether line, a command line, gives one of flags, as --NAME
// or --NAME=VALUE.
func usesFlag(line string, flags []string) bool {
	for _, word := range strings.Fields(line) {
		word, _, _ = strings.Cut(word, "=")
		if name, ok := strings.CutPrefix(word, "--"); ok && slices.Contains(flags, name) {
			return true
		}
	}
	return false
}

// name is the first word of s.Use, which cobra names the command by.
func (s Spec) name() string {
	name, _, _ := strings.Cut(strings.TrimSpace(s.Use), " ")
	return name
}

// command is s as a cobra command. path names s below the root of the
// tree, as Parsed.Command does: the root's is empty.
func (s Spec) command(opts Options, persistent []Flag, path []string, run func(*spf13.Command, Parsed) error) *spf13.Command {
	cmd := &spf13.Command{
		Use:     strings.TrimSpace(s.Use + " " + s.Args),
		Short:   s.Short,
		Long:    s.Long,
		Example: s.Example,
	}
	persistent = append(slices.Clone(persistent), s.Persistent...)
	for _, f := range s.Persistent {
		f.define(cmd, cmd.PersistentFlags(), opts)
	}
	for _, f := range s.Flags {
		f.define(cmd, cmd.Flags(), opts)
	}
	if len(s.Commands) > 0 {
		cmd.Args = spf13.NoArgs
		// Without a command, the help; with one it does not know, an
		// error, which cobra gives only for a command that runs.
		cmd.RunE = func(c *spf13.Command, _ []string) error { return c.Help() }
		for _, sub := range s.Commands {
			cmd.AddCommand(sub.command(opts, persistent, append(slices.Clone(path), sub.name()), run))
		}
		return cmd
	}
	cmd.Args = argsOf(s.Args)
	flags := append(slices.Clone(persistent), s.Flags...)
	cmd.RunE = func(c *spf13.Command, args []string) error {
		values := map[string]any{}
		var given []string
		for _, f := range flags {
			if c.Flags().Changed(f.Name) || f.Type == "text" && opts.Files && c.Flags().Changed(fileFlag(f.Name)) {
				given = append(given, f.Name)
			}
			v, err := f.value(c, opts)
			if err != nil {
				return err
			}
			values[f.Name] = v
		}
		slices.Sort(given)
		return run(c, Parsed{Command: strings.Join(path, " "), Args: args, Flags: values, Given: given})
	}
	return cmd
}

// argsOf checks the arguments of a command against usage: each word is
// one argument, one in brackets may be left out, and one that ends in
// "..." takes any number more.
func argsOf(usage string) spf13.PositionalArgs {
	least, most, many := 0, 0, false
	for _, word := range strings.Fields(usage) {
		most++
		if !strings.HasPrefix(word, "[") {
			least++
		}
		many = many || strings.HasSuffix(strings.TrimSuffix(word, "]"), "...")
	}
	switch {
	case most == 0:
		return spf13.NoArgs
	case many:
		return spf13.MinimumNArgs(least)
	case least == most:
		return spf13.ExactArgs(most)
	}
	return spf13.RangeArgs(least, most)
}

func (f Flag) define(cmd *spf13.Command, fs *pflag.FlagSet, opts Options) {
	desc := f.Desc
	if len(f.Enum) > 0 && !containsAll(desc, f.Enum) {
		desc = strings.TrimSpace(desc + " (" + strings.Join(f.Enum, ", ") + ")")
	}
	switch f.Type {
	case "strings":
		fs.StringArray(f.Name, nil, desc+" (repeats)")
	case "bool":
		fs.Bool(f.Name, f.Default == "true", desc)
	case "text":
		fs.String(f.Name, "", desc)
		if opts.Files {
			fs.String(fileFlag(f.Name), "", "read --"+f.Name+" from a file, - for stdin")
			cmd.MarkFlagsMutuallyExclusive(f.Name, fileFlag(f.Name))
		}
	default:
		fs.String(f.Name, f.Default, desc)
	}
	if f.Required && !(f.Type == "text" && opts.Files) {
		_ = cmd.MarkFlagRequired(f.Name)
	}
}

// containsAll is whether desc names every one of vs.
func containsAll(desc string, vs []string) bool {
	for _, v := range vs {
		if !strings.Contains(desc, v) {
			return false
		}
	}
	return true
}

// value is f's value as c read it.
func (f Flag) value(c *spf13.Command, opts Options) (any, error) {
	fs := c.Flags()
	switch f.Type {
	case "strings":
		return fs.GetStringArray(f.Name)
	case "bool":
		return fs.GetBool(f.Name)
	case "text":
		if opts.Files && fs.Changed(fileFlag(f.Name)) {
			name, _ := fs.GetString(fileFlag(f.Name))
			text, err := readFile(name, opts.Stdin)
			if err != nil {
				return nil, fmt.Errorf("--%s-file: %w", f.Name, err)
			}
			return text, nil
		}
	}
	if !fs.Changed(f.Name) {
		if f.Required {
			return nil, fmt.Errorf("--%s is required", f.Name)
		}
		if f.Default == "" {
			return nil, nil
		}
	}
	v, _ := fs.GetString(f.Name)
	// A default no one gave is the method's to choose, in the enum or not.
	if len(f.Enum) > 0 && fs.Changed(f.Name) && !slices.Contains(f.Enum, v) {
		return nil, fmt.Errorf("--%s %q: give %s", f.Name, v, orList(f.Enum))
	}
	return v, nil
}

func readFile(name string, stdin io.Reader) (string, error) {
	if name != "-" {
		data, err := os.ReadFile(name)
		return string(data), err
	}
	if stdin == nil {
		stdin = os.Stdin
	}
	data, err := io.ReadAll(stdin)
	return string(data), err
}

// orList is "a, b or c".
func orList(vs []string) string {
	if len(vs) < 2 {
		return strings.Join(vs, "")
	}
	return strings.Join(vs[:len(vs)-1], ", ") + " or " + vs[len(vs)-1]
}
