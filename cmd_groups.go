package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alexeightsix/orbchestra/agent"
	"github.com/alexeightsix/orbchestra/runtime"
)

// The groups: `orbs THING VERB`, with the verbs that mean the same everywhere.

// ---- session

func sessionGroup() *cobra.Command {
	cmd := group("session", "Manage coding sessions", sessionLsCommand(), transferCommand("move", "orbs move"), transferCommand("clone", "orbs clone"))
	cmd.Long = "Manage coding sessions of Claude Code and Codex: move one into a new orb, or clone it."
	return cmd
}

// sessionShortCommand is `orbs move` and `orbs clone`, for `orbs session move` and `clone`.
func sessionShortCommand(verb string) *cobra.Command {
	return transferCommand(verb, "orbs session "+verb)
}

func sessionLsCommand() *cobra.Command {
	var flags listFlags
	var folder, which string
	cmd := &cobra.Command{
		Use:               "ls [OPTIONS] [NAME]",
		Short:             "List the coding sessions of this computer, or of an orb",
		Args:              between(0, 1),
		ValidArgsFunction: completeFirstName,
		RunE: func(_ *cobra.Command, args []string) error {
			query := url.Values{"orb": args, "folder": {folder}, "agent": {which}}
			var sessions []agent.Session
			if err := call("GET", "/v1/sessions?"+query.Encode(), nil, &sessions); err != nil {
				return err
			}
			return list(flags, sessions, func(s agent.Session) string { return s.ID }, []string{"AGENT", "ID", "FOLDER"},
				func(s agent.Session) []string { return []string{s.Agent, s.ID, s.Folder} })
		},
	}
	flags.add(cmd, "IDs")
	cmd.Flags().StringVar(&folder, "folder", "", "Only sessions in this project folder")
	cmd.Flags().StringVar(&which, "agent", "", "Only sessions of this agent: claude or codex")
	return cmd
}

// transferCommand is move and clone: another orb goes on with a coding session. The session
// is in an orb, or on this computer: the one of the folder that this runs in.
func transferCommand(verb, also string) *cobra.Command {
	var flags newOrbFlags
	var fromHost bool
	var session, folder, agent, to string
	var count int
	short := "Move a coding session into a new orb"
	if verb == "clone" {
		short = "Clone a coding session into a new orb"
	}
	what := map[string]string{"move": "The agent in the old orb ends, and the orb stops.", "clone": "The old orb goes on too."}
	cmd := &cobra.Command{
		Use:               verb + " [OPTIONS] NAME [NEW]",
		Short:             short,
		Long:              short + ": a new orb goes on with the newest coding session of an orb. " + what[verb] + "\nThe new orb has the conversation, and the project folder with git history, branch and changes that are not committed. What git ignores is left out.\nWith --from-host the session is one of this computer, the one of the folder you are in: orbs " + verb + " --from-host [NEW].",
		Annotations:       map[string]string{"also": also},
		Args:              between(0, 2),
		ValidArgsFunction: completeFirstName,
		RunE: func(cmd *cobra.Command, args []string) error {
			from := ""
			if !fromHost && len(args) > 0 {
				from, args = args[0], args[1:]
			} else if !fromHost || len(args) > 1 {
				return usageFor(cmd, fmt.Sprintf("%q requires NAME, or --from-host.", cmd.CommandPath()))
			}
			name := strings.Join(args, "")
			body := flags.body(name)
			body["from"], body["session"], body["agent"], body["folder"], body["to"] = from, session, agent, folder, to
			if fromHost {
				absolute, err := filepath.Abs(folder) // without one, the folder that this runs in
				if err != nil {
					return err
				}
				body["folder"] = absolute
			}
			if count > 0 {
				body["count"] = count
			}
			return transfer(verb, body, to)
		},
	}
	flags.add(cmd)
	cmd.Flags().BoolVar(&fromHost, "from-host", false, "Take the session from this computer, not from an orb")
	cmd.Flags().StringVar(&session, "session", "", "The `ID` of the session (default the newest)")
	cmd.Flags().StringVar(&folder, "folder", "", "The project folder of the session")
	cmd.Flags().StringVar(&agent, "agent", "", "Only sessions of this agent: claude or codex")
	cmd.Flags().StringVar(&to, "to", "", "Make the new orb on another `HOST`, a name for ssh whose orbs does it")
	if verb == "clone" {
		cmd.Flags().IntVar(&count, "count", 0, "How many orbs to make (default 1)")
	}
	return cmd
}

func transfer(verb string, body map[string]any, to string) error {
	var made []runtime.Orb
	if err := call("POST", "/v1/sessions/"+verb, body, &made); err != nil {
		return err
	}
	for _, orb := range made {
		if to != "" { // it is on that host: there is nothing to follow here
			fmt.Fprintln(os.Stderr, strings.Join(orb.Log, "\n"))
		} else if err := awaitReady(orb.Name); err != nil {
			return err
		}
		fmt.Println(orb.Name)
	}
	return nil
}

// ---- base

func baseGroup() *cobra.Command {
	cmd := group("base", "Manage the base: the machine that all orbs are copied from", baseLsCommand(), baseInspectCommand(), baseBuildCommand(), baseRmCommand(), baseLogsCommand())
	cmd.Long = "Manage the base: the machine that all orbs are copied from. The next orb builds it if it is missing."
	return cmd
}

func getBase() (runtime.Base, error) {
	var b runtime.Base
	err := call("GET", "/v1/base", nil, &b)
	return b, err
}

func baseLsCommand() *cobra.Command {
	var flags listFlags
	cmd := &cobra.Command{
		Use:   "ls [OPTIONS]",
		Short: "List the base",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			b, err := getBase()
			bases := []runtime.Base{b}
			if b.State == "missing" {
				bases = nil
			}
			if err != nil {
				return err
			}
			return list(flags, bases, func(b runtime.Base) string { return b.Name }, []string{"NAME", "STATE", "BUILT"},
				func(b runtime.Base) []string {
					built := ""
					if b.BuiltAt != nil {
						built = ago(*b.BuiltAt)
					}
					return []string{b.Name, b.State, built}
				})
		},
	}
	flags.add(cmd, "names")
	return cmd
}

func baseInspectCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "inspect",
		Short: "Show all that is known of the base, as JSON",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			b, err := getBase()
			if err != nil {
				return err
			}
			return printJSON([]runtime.Base{b})
		},
	}
}

func baseBuildCommand() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "build [OPTIONS]",
		Short: "Build the base, or apply the flake and the module as they are now",
		Long:  "Build the base, or apply the flake and the module as they are now, and show the progress. Nothing is done when it is up to date, unless --force.\nA new orb does this by itself when the base is behind.",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			begun := time.Now().Add(-time.Second)
			var b runtime.Base
			if err := call("POST", "/v1/base/build", map[string]bool{"force": force}, &b); err != nil {
				return err
			}
			ctx, stop := context.WithCancel(context.Background())
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				followBaseLog(ctx, begun)
			}()
			defer func() { // a followed log has no end, and its last lines may still come
				time.Sleep(time.Second)
				stop()
				<-ended
			}()
			for b.State == "building" || time.Since(begun) < 2*time.Second {
				time.Sleep(500 * time.Millisecond)
				var err error
				if b, err = getBase(); err != nil {
					return err
				}
			}
			if b.Error != "" {
				return errors.New(b.Error)
			}
			fmt.Println(b.Name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Apply it also when the base is up to date")
	return cmd
}

// followBaseLog shows what is added to the log of the base, until ctx ends. The first build
// makes that log, so it may not be there yet.
func followBaseLog(ctx context.Context, since time.Time) {
	for ctx.Err() == nil {
		res, err := openUntil(ctx, "GET", "/v1/base/logs?follow=true&since="+url.QueryEscape(since.Format(time.RFC3339)), nil)
		if err == nil {
			io.Copy(os.Stderr, res.Body)
			res.Body.Close()
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func baseRmCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "rm",
		Short: "Delete the base: the next orb builds it anew",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := call("DELETE", "/v1/base", nil, nil); err != nil {
				return err
			}
			fmt.Println("nixos-base")
			return nil
		},
	}
}

func baseLogsCommand() *cobra.Command {
	var follow bool
	var since string
	var tail int
	cmd := &cobra.Command{
		Use:   "logs [OPTIONS]",
		Short: "Show how the base was built and changed",
		Args:  between(0, 0),
		RunE:  func(_ *cobra.Command, _ []string) error { return showLog("/v1/base/logs", follow, since, tail) },
	}
	logFlags(cmd, &follow, &since, &tail)
	return cmd
}

// ---- pool

func poolGroup() *cobra.Command {
	return group("pool", "Manage the cores and memory that all orbs share", poolInspectCommand(), poolSetCommand())
}

func poolInspectCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "inspect",
		Short: "Show the pool: what is shared, used and free, as JSON",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			var pool *runtime.Pool
			if err := call("GET", "/v1/pool", nil, &pool); err != nil {
				return err
			}
			return printJSON([]*runtime.Pool{pool})
		},
	}
}

func poolSetCommand() *cobra.Command {
	var cores, memory int
	cmd := &cobra.Command{
		Use:   "set [OPTIONS]",
		Short: "Change the size of the pool",
		Long:  "Change the size of the pool. 0 is what suits the host. Less applies within seconds. More does too, up to what the driver has: orbs pool inspect says what waits for a restart of it, which stops everything in OrbStack. Ask the user first.",
		Args:  between(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			body := map[string]int{}
			for name, value := range map[string]int{"cores": cores, "memory": memory} {
				if cmd.Flags().Changed(name) {
					body[name] = value
				}
			}
			var changed []runtime.Setting
			if err := call("PATCH", "/v1/pool", body, &changed); err != nil {
				return err
			}
			for _, s := range changed {
				fmt.Println(s.Key)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&cores, "cores", 0, "Cores that all orbs share")
	cmd.Flags().IntVar(&memory, "memory", 0, "MiB of memory that all orbs share")
	return cmd
}

// ---- config

func configGroup() *cobra.Command {
	return group("config", "Manage the settings", configLsCommand(), configGetCommand(), configSetCommand(), configUnsetCommand(), configEditCommand())
}

func settingsList(key string) (all []runtime.Setting, err error) {
	path := "/v1/config"
	if key != "" {
		path += "?key=" + url.QueryEscape(key)
	}
	return all, call("GET", path, nil, &all)
}

func configLsCommand() *cobra.Command {
	var flags listFlags
	cmd := &cobra.Command{
		Use:   "ls [OPTIONS]",
		Short: "List the settings and what they are now",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			all, err := settingsList("")
			if err != nil {
				return err
			}
			all = slices.DeleteFunc(all, func(s runtime.Setting) bool { return s.Type == "table" }) // its lines follow
			return list(flags, all, func(s runtime.Setting) string { return s.Key }, []string{"KEY", "VALUE", "FROM"},
				func(s runtime.Setting) []string {
					value, _ := json.Marshal(s.Value)
					return []string{s.Key, string(value), map[bool]string{true: "config.toml", false: "default"}[s.Set]}
				})
		},
	}
	flags.add(cmd, "keys")
	return cmd
}

func configGetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get KEY",
		Short: "Show what a setting is now",
		Args:  exactly(1, "KEY"),
		RunE: func(_ *cobra.Command, args []string) error {
			found, err := settingsList(args[0])
			if err != nil {
				return err
			}
			if text, ok := found[0].Value.(string); ok {
				fmt.Println(text)
				return nil
			}
			return json.NewEncoder(os.Stdout).Encode(found[0].Value)
		},
	}
}

func setSetting(key string, value any) error {
	var s runtime.Setting
	if err := call("PATCH", "/v1/config", map[string]any{"key": key, "value": value}, &s); err != nil {
		return err
	}
	fmt.Println(s.Key)
	return nil
}

func configSetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "set KEY VALUE",
		Short: "Change a setting",
		Long:  "Change a setting. It applies at once, but driver, user and uid when the daemon restarts. VALUE is text, or JSON for a list.",
		Args:  exactly(2, "KEY VALUE"),
		RunE:  func(_ *cobra.Command, args []string) error { return setSetting(args[0], args[1]) },
	}
}

func configUnsetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "unset KEY",
		Short: "Make a setting what it is by default",
		Args:  exactly(1, "KEY"),
		RunE:  func(_ *cobra.Command, args []string) error { return setSetting(args[0], nil) },
	}
}

func configEditCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "edit",
		Short: "Change the settings in your editor",
		Long:  "Change the settings in your editor, as a line `KEY = VALUE` for each that is set. A line that you add or change sets it, and one that you remove makes it what it is by default.",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			all, err := settingsList("")
			if err != nil {
				return err
			}
			before := map[string]string{}
			var text strings.Builder
			for _, s := range all {
				if value, err := json.Marshal(s.Value); s.Set && s.Type != "table" && err == nil {
					before[s.Key] = string(value)
					fmt.Fprintf(&text, "%s = %s\n", s.Key, value)
				}
			}
			file, after, err := editedText(text.String(), "orbs-config-*.txt")
			if err != nil {
				return err
			}
			defer os.Remove(file)
			return applyEdit(before, string(after))
		},
	}
}

// applyEdit sets what is new or changed in the edited lines, and unsets what is gone.
func applyEdit(before map[string]string, edited string) error {
	now := map[string]string{}
	for line := range strings.Lines(edited) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), " = "); ok && !strings.HasPrefix(key, "#") {
			now[key] = value
		}
	}
	keys := maps.Clone(before)
	maps.Copy(keys, now)
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		value, kept := now[key]
		if kept && value == before[key] {
			continue
		}
		var parsed any
		if kept && json.Unmarshal([]byte(value), &parsed) != nil {
			return fmt.Errorf("%s: %s is not JSON: text is in quotes", key, value)
		}
		if err := setSetting(key, parsed); err != nil {
			return err
		}
	}
	return nil
}

// ---- prompt

func promptGroup() *cobra.Command {
	cmd := group("prompt", "Manage what agents in orbs are told", promptLsCommand(), promptGetCommand(), promptSetCommand(), promptEditCommand(), promptUnsetCommand())
	cmd.Long = "Manage what agents in orbs are told. There is one prompt for all agents, and one for each agent after it: --agent claude, codex or opencode."
	return cmd
}

func promptPath(agent string) string {
	if agent == "" {
		return "/v1/prompt"
	}
	return "/v1/prompt/" + url.PathEscape(agent)
}

func addAgentFlag(cmd *cobra.Command, agent *string) {
	cmd.Flags().StringVar(agent, "agent", "", "The prompt of this agent only, after the one for all")
	cmd.RegisterFlagCompletionFunc("agent", completeWords(runtime.Providers...))
}

func promptLsCommand() *cobra.Command {
	var flags listFlags
	cmd := &cobra.Command{
		Use:   "ls [OPTIONS]",
		Short: "List the prompts: the one for all agents, and those of agents",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			var now runtime.Prompt
			if err := call("GET", "/v1/prompt", nil, &now); err != nil {
				return err
			}
			all := append([]runtime.Provider{{Name: "all", Set: !now.Default}}, now.Providers...)
			return list(flags, all, func(p runtime.Provider) string { return p.Name }, []string{"AGENT", "SET"},
				func(p runtime.Provider) []string {
					return []string{p.Name, map[bool]string{true: "yes", false: "no"}[p.Set]}
				})
		},
	}
	flags.add(cmd, "agents")
	return cmd
}

func promptGetCommand() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:   "get [OPTIONS]",
		Short: "Show a prompt",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			var now runtime.Prompt
			if err := call("GET", promptPath(agent), nil, &now); err != nil {
				return err
			}
			if now.Default && now.Text != "" {
				fmt.Fprintln(os.Stderr, "Not set, so orbs use the one of their machine config. Unless you changed it there:")
			} else if now.Default {
				fmt.Fprintln(os.Stderr, "Not set.")
				return nil
			}
			fmt.Println(strings.TrimRight(now.Text, "\n"))
			return nil
		},
	}
	addAgentFlag(cmd, &agent)
	return cmd
}

const promptSaved = "Saved. Running orbs get it now, others when they start. Agents that already run keep the old one until they are restarted."

func savePrompt(agent, text string) error {
	if err := call("PUT", promptPath(agent), map[string]string{"text": text}, nil); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, promptSaved)
	return nil
}

func promptSetCommand() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:   "set [OPTIONS] FILE",
		Short: "Set a prompt from a file, or from - for the input",
		Args:  exactly(1, "FILE"),
		RunE: func(_ *cobra.Command, args []string) error {
			var text []byte
			var err error
			if args[0] == "-" {
				text, err = io.ReadAll(os.Stdin)
			} else {
				text, err = os.ReadFile(args[0])
			}
			if err != nil {
				return err
			}
			return savePrompt(agent, string(text))
		},
	}
	addAgentFlag(cmd, &agent)
	return cmd
}

func promptEditCommand() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:   "edit [OPTIONS]",
		Short: "Change a prompt in your editor",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			var now runtime.Prompt
			if err := call("GET", promptPath(agent), nil, &now); err != nil {
				return err
			}
			file, text, err := editedText(now.Text, "orbs-prompt-*.md")
			if err != nil {
				return err
			}
			if string(text) == now.Text {
				os.Remove(file)
				fmt.Fprintln(os.Stderr, "Nothing changed.")
				return nil
			}
			if err := savePrompt(agent, string(text)); err != nil {
				return fmt.Errorf("%w\nWhat you wrote is in %s", err, file)
			}
			return os.Remove(file)
		},
	}
	addAgentFlag(cmd, &agent)
	return cmd
}

func promptUnsetCommand() *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:   "unset [OPTIONS]",
		Short: "Remove a prompt: orbs have the one of their machine config again",
		Args:  between(0, 0),
		RunE:  func(_ *cobra.Command, _ []string) error { return call("DELETE", promptPath(agent), nil, nil) },
	}
	addAgentFlag(cmd, &agent)
	return cmd
}

// ---- key

func keyGroup() *cobra.Command {
	return group("key", "Manage the Tailscale key, with which orbs join your tailnet by themselves", keySetCommand(), keyRmCommand())
}

func keySetCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "set",
		Short: "Save a Tailscale auth key",
		Long:  "Save a Tailscale auth key, so that orbs join and leave your tailnet by themselves. In a terminal it opens the page where you make one and asks for it, hidden. Otherwise it reads it from the input.",
		Args:  between(0, 0),
		RunE:  func(_ *cobra.Command, _ []string) error { return saveKey() },
	}
}

func keyRmCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "rm",
		Short: "Delete the Tailscale key",
		Args:  between(0, 0),
		RunE:  func(_ *cobra.Command, _ []string) error { return call("DELETE", "/v1/key", nil, nil) },
	}
}

// ---- system

func systemGroup() *cobra.Command {
	return group("system", "Manage the daemon", systemInfoCommand(), systemLogsCommand(), systemSchemaCommand(), systemServeCommand())
}

func systemInfoCommand() *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "info [OPTIONS]",
		Short: "Show what the daemon says of itself",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			var info runtime.Info
			if err := call("GET", "/v1/system", nil, &info); err != nil {
				return err
			}
			if format != "" {
				return formatted(os.Stdout, format, []runtime.Info{info})
			}
			return printTable(os.Stdout, [][]string{{"Driver:", info.Driver}, {"Running:", fmt.Sprint(info.Up)}, {"User:", info.User},
				{"Orbs:", fmt.Sprintf("%d, %d running", info.Orbs, info.Running)}, {"Socket:", info.Socket}, {"State:", info.State}})
		},
	}
	cmd.Flags().StringVar(&format, "format", "", "Format as JSON, or with a Go template")
	return cmd
}

func systemLogsCommand() *cobra.Command {
	var follow bool
	var since string
	var tail int
	cmd := &cobra.Command{
		Use:   "logs [OPTIONS]",
		Short: "Show what the daemon says by itself",
		Args:  between(0, 0),
		RunE:  func(_ *cobra.Command, _ []string) error { return showLog("/v1/logs/daemon", follow, since, tail) },
	}
	logFlags(cmd, &follow, &since, &tail)
	return cmd
}

func systemSchemaCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the API as an OpenAPI document",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			text, err := runtime.SchemaText()
			fmt.Print(string(text))
			return err
		},
	}
}

func systemServeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the daemon that all other commands ask",
		Args:  between(0, 0),
		RunE:  func(_ *cobra.Command, _ []string) error { return serve() },
	}
}

// ---- events

func eventsCommand() *cobra.Command {
	var follow, all bool
	var since, format string
	var tail int
	var filters []string
	cmd := &cobra.Command{
		Use:   "events [OPTIONS]",
		Short: "Show who did what: every call of the API that changed something or failed",
		Long:  "Show who did what: every call of the API that changed something or failed, and what the daemon did by itself. -f goes on with each new one.\nFilters are KEY=VALUE: orb (an orb), by (a part of the caller's name) and failed (true).\nIt has the commands that were run, with what looks like a secret hidden. The machine, the pane and the client's name are what the caller says of itself, not a proof.",
		Args:  between(0, 0),
		RunE: func(_ *cobra.Command, _ []string) error {
			query, err := eventQuery(filters, since, tail, follow, all)
			if err != nil {
				return err
			}
			return showEvents(query, follow, format)
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Go on with each new one")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "Also the reads that went well")
	cmd.Flags().StringVar(&since, "since", "", "Only what ended after this: a time like 2026-01-31T18:00:00Z, or how long ago, like 2h")
	cmd.Flags().IntVarP(&tail, "tail", "n", 0, "Only the last `N` (default 100)")
	cmd.Flags().StringArrayVar(&filters, "filter", nil, "Only what matches `KEY=VALUE`")
	cmd.Flags().StringVar(&format, "format", "", "Format as JSON (one object a line), or with a Go template")
	return cmd
}

func eventQuery(filters []string, since string, tail int, follow, all bool) (url.Values, error) {
	query := logQueryValues(follow, since, tail)
	for _, filter := range filters {
		key, value, ok := strings.Cut(filter, "=")
		if !ok || !slices.Contains([]string{"orb", "by", "failed"}, key) {
			return nil, fmt.Errorf("a filter is orb=NAME, by=WHO or failed=true, not %q", filter)
		}
		query.Set(key, value)
	}
	if all {
		query.Set("all", "true")
	}
	if since != "" && tail == 0 {
		query.Set("limit", "10000")
	}
	return query, nil
}

func showEvents(query url.Values, follow bool, format string) error {
	res, err := open("GET", "/v1/logs/api?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	decoder := json.NewDecoder(res.Body)
	show := func(l runtime.LogLine) error {
		if format != "" {
			return formatted(os.Stdout, format, []runtime.LogLine{l})
		}
		fmt.Println(logLine(l))
		return nil
	}
	if follow { // one object a line, as long as it goes on
		for {
			var l runtime.LogLine
			if err := decoder.Decode(&l); err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return err
			}
			if err := show(l); err != nil {
				return err
			}
		}
	}
	var lines []runtime.LogLine
	if err := decoder.Decode(&lines); err != nil {
		return err
	}
	for _, l := range lines {
		if err := show(l); err != nil {
			return err
		}
	}
	return nil
}

// ---- ssh

// sshValueFlags are the flags of ssh that take a value in the next argument.
const sshValueFlags = "bcDEeFIiJLlmOopQRSWw"

func sshCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ssh [SSH OPTIONS] NAME [COMMAND...]",
		Short: "Open SSH to an orb",
		Long: "Open SSH to an orb as its user, through the driver: it needs no open port and no Tailscale, but a key in authorized_keys. The host key is the one that the daemon read in the orb itself. Flags of ssh, such as -L or -A, go to ssh. Everything after NAME goes to ssh unchanged.\n" +
			"--config prints lines for ~/.ssh/config that make `ssh orb-NAME`, scp, rsync and editors reach all orbs of this computer by name, in the same way. That needs OpenSSH 8.5 or newer, and orbs in the PATH.\n" +
			"--known-hosts NAME prints the host key of an orb, in the form of a known_hosts file.",
		Example:            "  orbs ssh demo\n  orbs ssh -A demo\n  orbs ssh demo -L 8080:localhost:8080\n  orbs ssh demo ls -l",
		Annotations:        map[string]string{passesExitCode: "yes"},
		DisableFlagParsing: true, // flags are ssh's
		ValidArgsFunction:  completeNames,
		RunE:               func(cmd *cobra.Command, args []string) error { return finish(runSSH(cmd, args)) },
	}
	return cmd
}

func runSSH(cmd *cobra.Command, args []string) (int, error) {
	var flags []string
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch flag := args[0]; {
		case flag == "-h" || flag == "--help":
			return 0, cmd.Help()
		case flag == "--config":
			var answer struct{ Config string }
			err := call("GET", "/v1/ssh", nil, &answer)
			fmt.Print(answer.Config)
			return 0, err
		case flag == "--known-hosts" && len(args) > 1:
			return 0, printKnownHosts(args[1])
		case len(flag) == 2 && strings.Contains(sshValueFlags, flag[1:]) && len(args) > 1:
			flags, args = append(flags, flag, args[1]), args[2:]
		default:
			flags, args = append(flags, flag), args[1:]
		}
	}
	if len(args) == 0 {
		return failedItself, usageFor(cmd, `"orbs ssh" requires NAME.`)
	}
	var target runtime.SSHTarget
	if err := call("POST", orbPath(args[0])+"/ssh", nil, &target); err != nil {
		return failedItself, err
	}
	return connect(target, flags, args[1:])
}

// printKnownHosts writes the host key of an orb as a known_hosts line for the name that ssh
// asked about, which is what ssh's KnownHostsCommand needs.
func printKnownHosts(name string) error {
	var target runtime.SSHTarget
	if err := call("POST", orbPath(name)+"/ssh", nil, &target); err != nil {
		return err
	}
	if target.HostKey != "" {
		fmt.Println(name, target.HostKey)
	}
	return nil
}

// connect runs ssh. Its host key is the one that the daemon read; without one, a new key is
// accepted and a changed one is not.
func connect(target runtime.SSHTarget, flags, rest []string) (int, error) {
	known, err := os.CreateTemp("", "orbs-known-hosts-*")
	if err != nil {
		return failedItself, err
	}
	defer os.Remove(known.Name())
	if target.HostKey != "" {
		fmt.Fprintln(known, target.Name, target.HostKey)
	}
	if err := known.Close(); err != nil {
		return failedItself, err
	}
	self, err := os.Executable()
	if err != nil {
		return failedItself, err
	}
	return runChild(sshArgv(self, target, known.Name(), flags, rest))
}

func sshArgv(self string, target runtime.SSHTarget, knownHosts string, flags, rest []string) []string {
	checking := "accept-new"
	if target.HostKey != "" {
		checking = "yes"
	}
	argv := []string{"ssh", "-o", "UserKnownHostsFile=" + knownHosts, "-o", "GlobalKnownHostsFile=/dev/null", "-o", "StrictHostKeyChecking=" + checking,
		"-o", "ProxyCommand=" + self + " exec --root " + target.Name + " sh -c '" + runtime.SSHServer + "'"}
	return append(append(append(argv, flags...), target.User+"@"+target.Name), rest...)
}

// ---- the rest

func apiCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "api METHOD PATH [JSON]",
		Short:   "Call the API, and print its answer as JSON",
		Long:    "Call the API, and print its answer as JSON. Errors go to stderr, with exit status 1.\nThe API is described by `orbs system schema`.",
		Example: "  orbs api GET /v1/orbs\n  orbs api POST /v1/orbs '{\"name\":\"demo\"}'",
		Args:    between(2, 3),
		RunE: func(_ *cobra.Command, args []string) error {
			var body any
			if len(args) > 2 {
				body = json.RawMessage(args[2])
			}
			res, err := open(strings.ToUpper(args[0]), args[1], body)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			_, err = io.Copy(os.Stdout, res.Body) // as the API answers: JSON, or the text of a log
			return err
		},
	}
}

func guideCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "guide",
		Short: "Show how a coding agent makes and uses orbs",
		Args:  between(0, 0),
		Run:   func(*cobra.Command, []string) { fmt.Print(guide) },
	}
}

func versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show the version",
		Args:  between(0, 0),
		Run:   func(*cobra.Command, []string) { fmt.Println("orbs", version) },
	}
}

func completionCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:       "completion bash|zsh|fish",
		Short:     "Print the completion script of a shell, with the names of orbs",
		Long:      "Print the completion script of a shell. The Nix package installs them.\nBy hand, for zsh: orbs completion zsh > ~/.zfunc/_orbs",
		Args:      exactly(1, "SHELL"),
		ValidArgs: []string{"bash", "zsh", "fish"},
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "bash":
				return cmd.Root().GenBashCompletionV2(os.Stdout, true)
			case "zsh":
				return cmd.Root().GenZshCompletion(os.Stdout)
			case "fish":
				return cmd.Root().GenFishCompletion(os.Stdout, true)
			}
			return usageFor(cmd, fmt.Sprintf("there is no completion for %q: bash, zsh or fish.", args[0]))
		},
	}
	return cmd
}

func startCommand() *cobra.Command {
	return changeCommand("start", "Start orbs", "start")
}

func stopCommand() *cobra.Command {
	return changeCommand("stop", "Stop orbs", "stop")
}

func restartCommand() *cobra.Command {
	cmd := changeCommand("restart", "Stop orbs and start them again", "restart")
	cmd.Long = "Stop orbs and start them again, as one step. They keep their names, priorities and marks. A stopped orb is started."
	return cmd
}

func statsCommand() *cobra.Command {
	var flags listFlags
	var live bool
	cmd := &cobra.Command{
		Use:               "stats [OPTIONS] [NAME...]",
		Short:             "Show what orbs use and may use of the pool",
		Long:              "Show what orbs use and may use of the pool: cores and memory. -f shows all of them live, in the terminal.",
		Args:              between(0, 1<<10),
		ValidArgsFunction: completeNames,
		RunE: func(cmd *cobra.Command, names []string) error {
			if live && len(names) > 0 {
				return usageFor(cmd, "-f shows all orbs: leave out the names.")
			}
			if live {
				return fullScreen(true)
			}
			return showStats(flags, names)
		},
	}
	flags.add(cmd, "names")
	cmd.Flags().BoolVarP(&live, "follow", "f", false, "Show all orbs live, until you quit")
	return cmd
}

// usageRow is what one orb uses, with its name.
type usageRow struct {
	Name string `json:"name"`
	runtime.Usage
}

func showStats(flags listFlags, names []string) error {
	var pool *runtime.Pool
	if err := call("GET", "/v1/pool", nil, &pool); err != nil {
		return err
	}
	if pool == nil {
		return errors.New("the driver isn't running, so nothing is known of use")
	}
	var rows []usageRow
	for _, name := range slices.Sorted(maps.Keys(pool.Machines)) {
		if cleaned, _ := runtime.CleanName(name); len(names) == 0 || slices.ContainsFunc(names, func(n string) bool { c, _ := runtime.CleanName(n); return c == cleaned }) {
			rows = append(rows, usageRow{name, pool.Machines[name]})
		}
	}
	return list(flags, rows, func(r usageRow) string { return r.Name }, []string{"NAME", "CORES", "MEMORY", "LOAD", "PRIORITY"},
		func(r usageRow) []string {
			return []string{r.Name, fmt.Sprintf("%.2f / %.1f", r.Cores, r.MaxCores), mebibytes(r.Memory) + " / " + mebibytes(r.MaxMemory), fmt.Sprintf("%.2f", r.Load), r.Priority}
		})
}

func mebibytes(mib int) string {
	if mib >= 1024 {
		return strconv.FormatFloat(float64(mib)/1024, 'f', 1, 64) + " GiB"
	}
	return fmt.Sprint(mib, " MiB")
}

// filterQuery is the filters of a command as the API takes them.
func filterQuery(filters []string) string { return url.Values{"filter": filters}.Encode() }

func logQueryValues(follow bool, since string, tail int) url.Values {
	query := url.Values{}
	if follow {
		query.Set("follow", "true")
	}
	if since != "" {
		query.Set("since", since)
	}
	if tail > 0 {
		query.Set("limit", fmt.Sprint(tail))
	}
	return query
}

func logQuery(follow bool, since string, tail int) string {
	return logQueryValues(follow, since, tail).Encode()
}
