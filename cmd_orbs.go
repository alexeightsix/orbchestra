package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alexeightsix/orbchestra/runtime"
)

// The commands for orbs themselves. They stand directly under `orbs`, as Docker's `ps` and
// `run` do for containers.

// newOrbFlags are what an orb is made with: create, run, session move and session clone take them.
type newOrbFlags struct{ pattern, priority, length string }

func (f *newOrbFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.pattern, "pattern", "", "Make the name from this pattern, like 'fix-{noun}'")
	cmd.Flags().StringVar(&f.priority, "priority", "", "Its priority in the pool: low, normal or high")
	cmd.Flags().StringVar(&f.length, "for", "", "How long the priority lasts, like 30m: then it is normal again")
	cmd.RegisterFlagCompletionFunc("priority", completeWords("low", "normal", "high"))
}

func (f newOrbFlags) body(name string) map[string]any {
	return map[string]any{"name": name, "pattern": f.pattern, "priority": f.priority, "for": f.length}
}

// makeOrb makes an orb and returns when it can be used. The progress goes to stderr, so that
// stdout has the name alone.
func makeOrb(body map[string]any) (string, error) {
	var made runtime.Orb
	if err := call("POST", "/v1/orbs", body, &made); err != nil {
		return "", err
	}
	if err := awaitReady(made.Name); err != nil {
		return made.Name, err
	}
	var pool *runtime.Pool
	if err := call("GET", "/v1/pool", nil, &pool); err == nil && pool != nil && pool.Disk.Warning != "" {
		fmt.Fprintln(os.Stderr, "Warning:", pool.Disk.Warning)
	}
	return made.Name, nil
}

func awaitReady(name string) error {
	_, err := follow(os.Stderr, orbPath(name), usable...)
	return err
}

func createCommand() *cobra.Command {
	var flags newOrbFlags
	cmd := &cobra.Command{
		Use:   "create [OPTIONS] [NAME]",
		Short: "Make an orb",
		Long:  "Make an orb and return when it can be used. It takes seconds, but minutes for the first one ever and after a change of the machine config.\nWithout a name it gets one from the setting names.pattern. The name is all that is printed.",
		Args:  between(0, 1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := strings.Join(args, "")
			if len(args) == 1 && name == "" {
				return errors.New("the name is empty")
			}
			made, err := makeOrb(flags.body(name))
			if err == nil {
				fmt.Println(made)
			}
			return err
		},
	}
	flags.add(cmd)
	return cmd
}

func runCommand() *cobra.Command {
	var flags newOrbFlags
	var name string
	var remove, root bool
	cmd := &cobra.Command{
		Use:         "run [OPTIONS] COMMAND [ARG...]",
		Short:       "Make an orb and run a command in it",
		Long:        "Make an orb, run a command in it, and exit with the command's own status. Everything after COMMAND goes to it unchanged.\nThe orb stays, unless --rm deletes it when the command is done.",
		Args:        atLeast(1),
		Annotations: map[string]string{passesExitCode: "yes"},
		RunE: func(_ *cobra.Command, args []string) error {
			made, err := makeOrb(flags.body(name))
			if err != nil {
				return err
			}
			if !remove {
				fmt.Fprintln(os.Stderr, made)
			}
			code, err := execIn(made, root, args)
			if remove {
				err = errors.Join(err, call("DELETE", orbPath(made)+"?force=true", nil, nil))
			}
			return finish(code, err)
		},
	}
	flags.add(cmd)
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVar(&name, "name", "", "Give the orb this name")
	cmd.Flags().BoolVar(&remove, "rm", false, "Delete the orb when the command is done")
	cmd.Flags().BoolVar(&root, "root", false, "Run the command as root, not as the orb's user")
	return cmd
}

func execCommand() *cobra.Command {
	var root bool
	cmd := &cobra.Command{
		Use:               "exec [OPTIONS] NAME COMMAND [ARG...]",
		Short:             "Run a command in an orb",
		Long:              "Run a command in an orb, in its home folder, and exit with the command's own status. Everything after NAME goes to the command unchanged. A stopped orb is started.\nThere is no shell: use `sh -c '...'` for cd, &&, | or >.",
		Example:           "  orbs exec demo uname -a\n  orbs exec demo sh -c 'cd app && make'\n  tar -cf - app | orbs exec demo tar -xf -",
		Args:              atLeast(2),
		Annotations:       map[string]string{passesExitCode: "yes"},
		ValidArgsFunction: completeFirstName,
		RunE: func(_ *cobra.Command, args []string) error {
			return finish(execIn(args[0], root, args[1:]))
		},
	}
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().BoolVar(&root, "root", false, "Run the command as root, not as the orb's user")
	return cmd
}

func execIn(name string, root bool, command []string) (int, error) {
	return runInOrb(name, "exec", map[string]any{"command": command, "root": root}, runChild)
}

// finish ends a command that passes on another one's exit code. Only a program that could not
// run is said here: all else that fails is an error of orbs itself, which exits with 125.
func finish(code int, err error) error {
	if err != nil && code != notFound && code != notExecutable {
		return err
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "orbs:", err)
	}
	if code != 0 {
		return exitCode(code)
	}
	return nil
}

func shellCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "shell NAME",
		Short:             "Open the shell of an orb",
		Long:              "Open the shell of an orb in this terminal, waiting for it if it is being made. The shell outlives the terminal: opening it again finds it as it was.\nIt needs a terminal: use exec in a script.",
		Args:              exactly(1, "NAME"),
		Annotations:       map[string]string{passesExitCode: "yes"},
		ValidArgsFunction: completeFirstName,
		RunE: func(_ *cobra.Command, args []string) error {
			return openShell(orbPath(args[0]))
		},
	}
}

func openShell(path string) error {
	orb, err := follow(os.Stderr, path, usable...)
	if unusable(orb) {
		return err
	}
	interrupted, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	for shown := false; orb.State == "login" && interrupted.Err() == nil; time.Sleep(300 * time.Millisecond) {
		if orb.URL != "" && !shown {
			fmt.Printf("\nTo put it on Tailscale, open %s\nCtrl+C skips this.\n", orb.URL)
			shown = true
		}
		if err := call("GET", path, nil, &orb); err != nil {
			return err
		}
	}
	stop()
	return become(path+"/attach", nil)
}

func lsCommand() *cobra.Command {
	var flags listFlags
	var filters []string
	cmd := &cobra.Command{
		Use:   "ls [OPTIONS]",
		Short: "List orbs",
		Long:  "List all orbs, the stopped ones too.\nFilters are KEY=VALUE: state, name (a part of it), priority and marked (true or false).",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			orbs := []runtime.Orb{}
			if err := call("GET", "/v1/orbs?"+filterQuery(filters), nil, &orbs); err != nil {
				return err
			}
			return list(flags, orbs, func(o runtime.Orb) string { return o.Name }, []string{"NAME", "STATUS", "PRIORITY", "DELETES"},
				func(o runtime.Orb) []string { return []string{o.Name, status(o), priorityText(o), deleteText(o)} })
		},
	}
	flags.add(cmd, "names")
	cmd.Flags().StringArrayVar(&filters, "filter", nil, "Only orbs that match `KEY=VALUE`")
	return cmd
}

func status(o runtime.Orb) string {
	switch {
	case o.State == "running" && o.Uptime > 0:
		return "Up " + lasting(o.Uptime)
	case o.State == "running":
		return "Up"
	case o.State == "login":
		return "Up, needs a Tailscale login"
	}
	return strings.ToUpper(o.State[:1]) + o.State[1:]
}

func priorityText(o runtime.Orb) string {
	if o.PriorityLeft == 0 {
		return o.Priority
	}
	return o.Priority + " (" + lasting(o.PriorityLeft) + " left)"
}

func deleteText(o runtime.Orb) string {
	switch {
	case o.GCAt == nil:
		return ""
	case o.GCLeft <= 1:
		return "now"
	}
	return "in " + lasting(o.GCLeft)
}

func inspectCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "inspect NAME [NAME...]",
		Short:             "Show all that is known of orbs, as JSON",
		Args:              atLeast(1),
		ValidArgsFunction: completeNames,
		RunE: func(_ *cobra.Command, names []string) error {
			found := []runtime.Orb{}
			err := eachOrb(names, func(name string) (string, error) {
				var o runtime.Orb
				err := call("GET", orbPath(name), nil, &o)
				found = append(found, o)
				return "", err
			})
			return errors.Join(printJSON(found), err)
		},
	}
}

// eachOrb does something to each named orb, and prints what it returns, if that is anything.
// What fails is said at once, and makes the exit status 1, but doesn't stop the others.
func eachOrb(names []string, do func(name string) (string, error)) error {
	failed := false
	for _, name := range names {
		shown, err := do(name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "orbs: %s: %v\n", name, err)
			failed = true
		} else if shown != "" {
			fmt.Println(shown)
		}
	}
	if failed {
		return exitCode(1)
	}
	return nil
}

// changeCommand is for start, stop and restart: one request for each orb.
func changeCommand(verb, short, route string) *cobra.Command {
	return &cobra.Command{
		Use:               verb + " NAME [NAME...]",
		Short:             short,
		Args:              atLeast(1),
		ValidArgsFunction: completeNames,
		RunE: func(_ *cobra.Command, names []string) error {
			return eachOrb(names, func(name string) (string, error) {
				var o runtime.Orb
				err := call("POST", orbPath(name)+"/"+route, nil, &o)
				return o.Name, err
			})
		},
	}
}

func rebuildCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "rebuild NAME [NAME...]",
		Short:             "Apply the flake and the module as they are now to orbs",
		Long:              "Apply the flake and the module as they are now to orbs, one after the other. A stopped orb is started.\nNew orbs have them already.",
		Args:              atLeast(1),
		ValidArgsFunction: completeNames,
		RunE: func(_ *cobra.Command, names []string) error {
			return eachOrb(names, func(name string) (string, error) {
				if err := call("POST", orbPath(name)+"/update", nil, nil); err != nil {
					return "", err
				}
				orb, err := follow(os.Stderr, orbPath(name), "running", "stopped")
				return orb.Name, err
			})
		},
	}
}

func rmCommand() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:               "rm [OPTIONS] NAME [NAME...]",
		Short:             "Delete orbs and everything in them",
		Long:              "Delete orbs and everything in them, without asking. An orb that runs is refused unless you stop it first or use --force.",
		Args:              atLeast(1),
		ValidArgsFunction: completeNames,
		RunE: func(_ *cobra.Command, names []string) error {
			return eachOrb(names, func(name string) (string, error) {
				err := call("DELETE", orbPath(name)+"?force="+fmt.Sprint(force), nil, nil)
				cleaned, _ := runtime.CleanName(name)
				return cleaned, err
			})
		},
	}
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Delete an orb that runs")
	return cmd
}

func pruneCommand() *cobra.Command {
	var force bool
	var filters []string
	cmd := &cobra.Command{
		Use:   "prune [OPTIONS]",
		Short: "Delete all orbs that are stopped",
		Long:  "Delete all orbs that are stopped, after a question. Filters are as for ls.",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			var found runtime.Pruned
			if err := call("POST", "/v1/orbs/prune", map[string]any{"filter": filters, "dry_run": true}, &found); err != nil {
				return err
			}
			if len(found.Orbs) == 0 {
				return nil
			}
			if !force && !agreed(fmt.Sprintf("These orbs are stopped. Deleting them deletes all that is in them:\n  %s\nAre you sure?", strings.Join(found.Orbs, "\n  "))) {
				return exitCode(1)
			}
			// Those that were shown, and not one that stopped meanwhile. One that runs again is refused.
			return eachOrb(found.Orbs, func(name string) (string, error) {
				return name, call("DELETE", orbPath(name), nil, nil)
			})
		},
	}
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Do not ask")
	cmd.Flags().StringArrayVar(&filters, "filter", nil, "Only orbs that match `KEY=VALUE`")
	return cmd
}

// agreed asks a question and says whether the answer is yes.
func agreed(question string) bool {
	fmt.Fprint(os.Stderr, question+" [y/N] ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(answer)), "y")
}

func renameCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "rename NAME NEW",
		Short:             "Rename an orb",
		Args:              exactly(2, "NAME NEW"),
		ValidArgsFunction: completeFirstName,
		RunE: func(_ *cobra.Command, args []string) error {
			var o runtime.Orb
			err := call("PATCH", orbPath(args[0]), map[string]string{"name": args[1]}, &o)
			if err == nil {
				fmt.Println(o.Name)
			}
			return err
		},
	}
}

func waitCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "wait NAME [NAME...]",
		Short:             "Block until orbs can be used, then print their states",
		Args:              atLeast(1),
		ValidArgsFunction: completeNames,
		RunE: func(_ *cobra.Command, names []string) error {
			return eachOrb(names, func(name string) (string, error) {
				orb, err := follow(os.Stderr, orbPath(name), usable...)
				return orb.State, err
			})
		},
	}
}

func priorityCommand() *cobra.Command {
	var length string
	cmd := &cobra.Command{
		Use:   "priority [OPTIONS] NAME [low|normal|high]",
		Short: "Show or set the part of the pool that an orb gets",
		Long:  "Show or set the part of the pool that an orb gets beside others busy ones: high twice the part of a normal one, low half.\nWith --for it is normal again after that time.",
		Args:  between(1, 2),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, word string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 1 {
				return []string{"low", "normal", "high"}, cobra.ShellCompDirectiveNoFileComp
			}
			return completeFirstName(cmd, args, word)
		},
		RunE: func(_ *cobra.Command, args []string) error {
			var o runtime.Orb
			if len(args) == 1 {
				if length != "" {
					return errors.New("--for goes with a level to set")
				}
				if err := call("GET", orbPath(args[0]), nil, &o); err != nil {
					return err
				}
				fmt.Println(o.Priority)
				return nil
			}
			if err := call("POST", orbPath(args[0])+"/priority", map[string]string{"priority": args[1], "for": length}, &o); err != nil {
				return err
			}
			fmt.Println(o.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&length, "for", "", "How long the priority lasts, like 30m")
	return cmd
}

func gcCommand() *cobra.Command {
	var in string
	var cancel bool
	cmd := &cobra.Command{
		Use:               "gc [OPTIONS] NAME [NAME...]",
		Short:             "Delete orbs later, or keep them",
		Long:              "Mark orbs: they are deleted in an hour, or after --in. The user gets a notification of it. It waits until no terminal in the orb was used for 10 minutes.\n--cancel takes the mark away.",
		Args:              atLeast(1),
		ValidArgsFunction: completeNames,
		RunE: func(_ *cobra.Command, names []string) error {
			if cancel && in != "" {
				return errors.New("--cancel and --in don't go together")
			}
			return eachOrb(names, func(name string) (string, error) {
				var o runtime.Orb
				var err error
				if cancel {
					err = call("DELETE", orbPath(name)+"/gc", nil, &o)
				} else {
					err = call("POST", orbPath(name)+"/gc", map[string]string{"in": in}, &o)
				}
				return o.Name, err
			})
		},
	}
	cmd.Flags().StringVar(&in, "in", "", "Delete after this time, like 30m or 2h (default 1h)")
	cmd.Flags().BoolVar(&cancel, "cancel", false, "Take the mark away: keep the orb")
	return cmd
}

func logsCommand() *cobra.Command {
	var flags listFlags
	var follow, all bool
	var since string
	var tail int
	cmd := &cobra.Command{
		Use:               "logs [OPTIONS] NAME",
		Short:             "Show how an orb was made and updated",
		Long:              "Show what was done to an orb, also when it is gone. -f goes on with each line that is added.\n--list shows which logs there are: those of orbs, also of those that are gone, of the base, of the daemon and the API log.",
		Args:              between(0, 1),
		ValidArgsFunction: completeFirstName,
		RunE: func(cmd *cobra.Command, args []string) error {
			if all {
				return listLogs(flags)
			}
			if len(args) != 1 {
				return usageFor(cmd, `"orbs logs" requires 1 argument: NAME, or --list`)
			}
			return showLog("/v1/orbs/"+args[0]+"/logs", follow, since, tail)
		},
	}
	logFlags(cmd, &follow, &since, &tail)
	flags.add(cmd, "names")
	cmd.Flags().BoolVar(&all, "list", false, "List the logs that there are, not one")
	return cmd
}

func listLogs(flags listFlags) error {
	var files []runtime.LogFile
	if err := call("GET", "/v1/logs", nil, &files); err != nil {
		return err
	}
	return list(flags, files, func(f runtime.LogFile) string { return f.Name }, []string{"NAME", "KIND", "SIZE", "UPDATED"},
		func(f runtime.LogFile) []string {
			kind := f.Kind
			if f.Gone {
				kind += " (gone)"
			}
			return []string{f.Name, kind, sizeText(f.Size), ago(f.Updated)}
		})
}

func sizeText(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// logFlags are what every command that shows a log takes.
func logFlags(cmd *cobra.Command, follow *bool, since *string, tail *int) {
	cmd.Flags().BoolVarP(follow, "follow", "f", false, "Go on with each line that is added")
	cmd.Flags().StringVar(since, "since", "", "Only lines after this: a time like 2026-01-31T18:00:00Z, or how long ago, like 2h")
	cmd.Flags().IntVarP(tail, "tail", "n", 0, "Only the last `N` lines")
}

// showLog writes a text log to stdout.
func showLog(path string, follow bool, since string, tail int) error {
	return copyTo(os.Stdout, path+"?"+logQuery(follow, since, tail))
}

func cpCommand() *cobra.Command {
	return &cobra.Command{
		Use:         "cp SRC DEST",
		Short:       "Copy a file or folder between an orb and this computer",
		Long:        "Copy a file or folder into a folder, in either direction. One of the two is NAME:PATH, in the orb: relative to its home folder, or ~/ or /. A folder that isn't there is made.\nWithout a path, it goes into the home folder.",
		Example:     "  orbs cp ./app demo:\n  orbs cp demo:app/result.txt .",
		Args:        exactly(2, "SRC DEST"),
		Annotations: map[string]string{passesExitCode: "yes"},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, word string) ([]string, cobra.ShellCompDirective) {
			names, _ := completeNames(cmd, nil, word)
			for i := range names {
				names[i] = strings.SplitN(names[i], "\t", 2)[0] + ":"
			}
			return names, cobra.ShellCompDirectiveNoSpace
		},
		RunE: func(_ *cobra.Command, args []string) error {
			from, fromPath, fromOrb := splitOrbPath(args[0])
			to, toPath, toOrb := splitOrbPath(args[1])
			switch {
			case fromOrb == toOrb:
				return errors.New("one of SRC and DEST is in an orb, as NAME:PATH, and the other is a path here")
			case toOrb:
				return finish(copyIn(to, fromPath, toPath))
			}
			return finish(copyOut(from, fromPath, toPath))
		},
	}
}

// splitOrbPath splits NAME:PATH. A path here that has a colon is written ./a:b.
func splitOrbPath(arg string) (name, path string, inOrb bool) {
	name, path, found := strings.Cut(arg, ":")
	if !found || name == "" || strings.ContainsAny(name, "/.") {
		return "", arg, false
	}
	return name, path, true
}

// copyIn puts a file or folder of this computer into a folder of the orb.
func copyIn(name, from, to string) (int, error) {
	from = filepath.Clean(from)
	pack := exec.Command("tar", "-cf", "-", "-C", filepath.Dir(from), filepath.Base(from))
	return runInOrb(name, "cp", map[string]any{"path": to}, func(argv []string) (int, error) {
		return pipeThrough(pack, exec.Command(argv[0], argv[1:]...))
	})
}

// copyOut takes a file or folder of the orb into a folder here.
func copyOut(name, from, to string) (int, error) {
	folder := cmp.Or(to, ".")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return failedItself, err
	}
	return runInOrb(name, "cp", map[string]any{"path": from, "out": true}, func(argv []string) (int, error) {
		return pipeThrough(exec.Command(argv[0], argv[1:]...), exec.Command("tar", "-xf", "-", "-C", folder))
	})
}

// pipeThrough runs two commands, the output of the first being the input of the second. It
// returns the exit code of the one that failed.
func pipeThrough(from, to *exec.Cmd) (int, error) {
	from.Stderr, to.Stderr, to.Stdout = os.Stderr, os.Stderr, os.Stdout
	pipe, err := from.StdoutPipe()
	if err != nil {
		return failedItself, err
	}
	to.Stdin = pipe
	if err := from.Start(); err != nil {
		return notFound, err
	}
	if err := to.Start(); err != nil {
		from.Process.Kill()
		from.Wait()
		return notFound, err
	}
	toErr := to.Wait() // the pipe is read until then
	for _, err := range []error{from.Wait(), toErr} {
		var failed *exec.ExitError
		if errors.As(err, &failed) {
			return failed.ExitCode(), nil
		} else if err != nil {
			return failedItself, err
		}
	}
	return 0, nil
}
