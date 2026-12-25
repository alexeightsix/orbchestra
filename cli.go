package main

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/alexeightsix/orbchestra/runtime"
)

// The commands are laid out as Docker's: `orbs THING VERB`, and the verbs of orbs themselves
// directly under `orbs`, as `docker ps` is `docker container ls`. A verb means the same in
// every group: ls lists, inspect prints JSON, rm deletes, prune deletes what is unused.

const (
	commonGroup = "common"
	manageGroup = "manage"
	otherGroup  = "other"
)

// passesExitCode marks a command whose exit status is another program's. Its own failures
// then exit with 125, so that they can't be taken for that program's.
const passesExitCode = "passes-exit-code"

// version is set when it is built.
var version = "dev"

const helpTemplate = `Usage:  {{usageLine .}}
{{with or .Long .Short}}
{{. | trimTrailingWhitespaces}}
{{end}}{{if .Annotations.also}}
Aliases:
  {{.CommandPath}}, {{.Annotations.also}}
{{end}}{{if .HasExample}}
Examples:
{{.Example}}
{{end}}{{range .Groups}}{{$id := .ID}}
{{.Title}}
{{range $.Commands}}{{if and .IsAvailableCommand (eq .GroupID $id)}}  {{rpad .Name .NamePadding}}  {{.Short}}
{{end}}{{end}}{{end}}{{if and .HasAvailableSubCommands (not .Groups)}}
Commands:
{{range .Commands}}{{if .IsAvailableCommand}}  {{rpad .Name .NamePadding}}  {{.Short}}
{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}
Options:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}
{{end}}{{if .HasAvailableSubCommands}}
Run '{{.CommandPath}} COMMAND --help' for more information on a command.
{{end}}`

func usageLine(cmd *cobra.Command) string {
	return cmd.CommandPath() + strings.TrimPrefix(cmd.Use, cmd.Name())
}

// usageError says that a command was typed wrongly. It shows how it is used.
type usageError struct {
	cmd     *cobra.Command
	message string
}

func (e usageError) Error() string {
	return fmt.Sprintf("%s\nSee '%s --help'.\n\nUsage:  %s\n\n%s", e.message, e.cmd.CommandPath(), usageLine(e.cmd), e.cmd.Short)
}

func usageFor(cmd *cobra.Command, message string) error { return usageError{cmd, message} }

// between, atLeast and exactly check the arguments, as Docker says it.
func between(least, most int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		switch {
		case len(args) < least:
			return usageFor(cmd, fmt.Sprintf("%q requires at least %s.", cmd.CommandPath(), plural(least, "argument")))
		case len(args) > most && most == 0:
			return usageFor(cmd, fmt.Sprintf("%q accepts no arguments.", cmd.CommandPath()))
		case len(args) > most:
			return usageFor(cmd, fmt.Sprintf("%q requires at most %s.", cmd.CommandPath(), plural(most, "argument")))
		}
		return nil
	}
}

func atLeast(least int) cobra.PositionalArgs { return between(least, math.MaxInt) }

func exactly(n int, _ string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) != n {
			return usageFor(cmd, fmt.Sprintf("%q requires exactly %s.", cmd.CommandPath(), plural(n, "argument")))
		}
		return nil
	}
}

// group is a command that only has commands: `orbs base`.
func group(use, short string, commands ...*cobra.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:   use + " COMMAND",
		Short: short,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return noSuchCommand(cmd, args[0])
			}
			return cmd.Help()
		},
	}
	cmd.AddCommand(commands...)
	return cmd
}

func noSuchCommand(cmd *cobra.Command, word string) error {
	message := fmt.Sprintf("%q: unknown command %q.", cmd.CommandPath(), word)
	if near := closest(word, cmd.SuggestionsFor(word)); near != "" {
		message += fmt.Sprintf(" Did you mean %q?", near)
	}
	return usageError{cmd, message}
}

// closest says which of the names is most like word, if one is near: a few letters off, or
// one that begins with it.
func closest(word string, names []string) string {
	best, distance := "", 3
	for _, name := range names {
		d := editDistance(word, name)
		if strings.HasPrefix(name, word) {
			d = 1
		}
		if d < distance {
			best, distance = name, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	previous := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current := []int{i}
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current = append(current, min(previous[j]+1, current[j-1]+1, previous[j-1]+cost))
		}
		previous = current
	}
	return previous[len(b)]
}

var unknownFlag = regexp.MustCompile(`^unknown flag: --(\S+)`)

// flagError says what is wrong with a flag, and which one is meant.
func flagError(cmd *cobra.Command, err error) error {
	message := err.Error()
	if found := unknownFlag.FindStringSubmatch(message); found != nil {
		var names []string
		cmd.Flags().VisitAll(func(f *pflag.Flag) { names = append(names, f.Name) })
		if near := closest(found[1], names); near != "" {
			message += fmt.Sprintf(". Did you mean --%s?", near)
		}
	}
	return usageFor(cmd, message)
}

// newRoot is every command.
func newRoot() *cobra.Command {
	cobra.EnableCommandSorting = false
	root := &cobra.Command{
		Use:     "orbs [OPTIONS] COMMAND",
		Short:   "Disposable NixOS machines for coding agents",
		Long:    "Disposable NixOS machines for coding agents.\nWithout a command it opens the UI, in a terminal.",
		Version: version,
		Args:    cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return noSuchCommand(cmd, args[0])
			}
			if isTerminal(os.Stdin) && isTerminal(os.Stdout) {
				return fullScreen(false)
			}
			return cmd.Help()
		},
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			clientName = cmd.CommandPath() // what the API log calls this command
			if cmd.Parent() == nil {
				clientName = "orbs ui"
			}
		},
	}
	root.SetHelpTemplate(helpTemplate)
	root.SetUsageTemplate(helpTemplate)
	cobra.AddTemplateFunc("usageLine", usageLine)
	root.SetFlagErrorFunc(flagError)
	root.AddGroup(
		&cobra.Group{ID: commonGroup, Title: "Common Commands:"},
		&cobra.Group{ID: manageGroup, Title: "Management Commands:"},
		&cobra.Group{ID: otherGroup, Title: "Commands:"},
	)
	root.AddCommand(inGroup(commonGroup, createCommand(), runCommand(), execCommand(), shellCommand(), sshCommand(), lsCommand(), logsCommand(), rmCommand(),
		sessionShortCommand("move"), sessionShortCommand("clone"), versionCommand())...)
	root.AddCommand(inGroup(manageGroup, baseGroup(), configGroup(), keyGroup(), poolGroup(), promptGroup(), sessionGroup(), systemGroup())...)
	root.AddCommand(inGroup(otherGroup, apiCommand(), completionCommand(), cpCommand(), eventsCommand(), gcCommand(), guideCommand(), inspectCommand(),
		pruneCommand(), priorityCommand(), rebuildCommand(), renameCommand(), restartCommand(), startCommand(), statsCommand(), stopCommand(), waitCommand())...)
	root.SetHelpCommandGroupID(otherGroup)
	root.SetCompletionCommandGroupID(otherGroup)
	prepareHelp(root)
	return root
}

func inGroup(id string, commands ...*cobra.Command) []*cobra.Command {
	for _, cmd := range commands {
		cmd.GroupID = id
	}
	return commands
}

// prepareHelp words the flags that every command has as Docker does.
func prepareHelp(cmd *cobra.Command) {
	cmd.SuggestionsMinimumDistance = 2
	cmd.InitDefaultHelpFlag()
	cmd.Flags().Lookup("help").Usage = "Print usage"
	if cmd.Parent() == nil {
		cmd.InitDefaultVersionFlag()
		cmd.Flags().Lookup("version").Usage = "Print version information and quit"
	}
	for _, sub := range cmd.Commands() {
		prepareHelp(sub)
	}
}

// completeNames offers the names of the orbs that are not among args yet.
func completeNames(_ *cobra.Command, args []string, word string) ([]string, cobra.ShellCompDirective) {
	var orbs []runtime.Orb
	if call("GET", "/v1/orbs", nil, &orbs) != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for _, o := range orbs {
		if !slices.Contains(args, o.Name) && strings.HasPrefix(o.Name, word) {
			names = append(names, o.Name+"\t"+o.State)
		}
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

// completeFirstName is for commands that have a name first, and then something else.
func completeFirstName(cmd *cobra.Command, args []string, word string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}
	return completeNames(cmd, args, word)
}

func completeWords(words ...string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return words, cobra.ShellCompDirectiveNoFileComp
	}
}
