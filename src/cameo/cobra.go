package cameo

import "github.com/cameo-lang/cameo/src/lib/cobra"

// Cobra says what the program's Cobra.parse does (require "cobra"): the
// name the command line has, and whether a text flag reads a file. Call it
// before Run.
func (p *Program) Cobra(opts cobra.Options) {
	cobra.HostOf(p.in.State).SetOptions(opts)
}

// CommandLine runs the program for the command line it declares and
// returns that: Cobra.parse, and so a Cobra::CLI's run, reads no arguments
// and runs no command. The script's other top-level statements run as
// they do, so a script that is a command line does nothing else there.
func (p *Program) CommandLine() (cobra.Spec, error) {
	host := cobra.HostOf(p.in.State)
	host.Describe()
	if err := p.Run(); err != nil {
		return cobra.Spec{}, err
	}
	return host.Spec()
}
