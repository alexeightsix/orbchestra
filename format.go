package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"text/template"
	"time"

	"github.com/spf13/cobra"

	"github.com/alexeightsix/orbchestra/runtime"
)

// What the commands that list things have in common.

// listFlags are the options of every command that lists: ls, base ls, session ls and the others.
type listFlags struct {
	format string
	quiet  bool
}

func (l *listFlags) add(cmd *cobra.Command, names string) {
	cmd.Flags().StringVar(&l.format, "format", "", "Format as JSON (one object a line), or with a Go template, like '{{.name}} {{.state}}'")
	cmd.Flags().BoolVarP(&l.quiet, "quiet", "q", false, "Only show "+names)
}

// list prints items as the options say: names only, JSON, a template, or a table with a header.
func list[T any](l listFlags, items []T, name func(T) string, header []string, row func(T) []string) error {
	switch {
	case l.quiet:
		for _, item := range items {
			fmt.Println(name(item))
		}
		return nil
	case l.format != "":
		return formatted(os.Stdout, l.format, items)
	}
	rows := [][]string{header}
	for _, item := range items {
		rows = append(rows, row(item))
	}
	return printTable(os.Stdout, rows)
}

// formatted writes each item as a line of JSON, or through a template that names the fields
// as the JSON does.
func formatted[T any](w io.Writer, format string, items []T) error {
	var show func(any) error
	if format == "json" {
		show = func(item any) error { return json.NewEncoder(w).Encode(item) }
	} else {
		text, err := template.New("format").Parse(format)
		if err != nil {
			return fmt.Errorf("--format: %w", err)
		}
		show = func(item any) error {
			fields, err := asFields(item)
			if err == nil {
				err = text.Execute(w, fields)
			}
			fmt.Fprintln(w)
			return err
		}
	}
	for _, item := range items {
		if err := show(item); err != nil {
			return err
		}
	}
	return nil
}

// asFields is what JSON says of an item, as the template reads it.
func asFields(item any) (fields map[string]any, err error) {
	data, err := json.Marshal(item)
	if err == nil {
		err = json.Unmarshal(data, &fields)
	}
	return fields, err
}

func printTable(w io.Writer, rows [][]string) error {
	out := tabwriter.NewWriter(w, 0, 8, 3, ' ', 0)
	for _, row := range rows {
		fmt.Fprintln(out, strings.TrimRight(strings.Join(row, "\t"), "\t"))
	}
	return out.Flush()
}

// printJSON writes a value as indented JSON.
func printJSON(value any) error {
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return out.Encode(value)
}

// lasting is a time span in words: 5 minutes.
func lasting(seconds int) string {
	switch {
	case seconds >= 48*3600:
		return plural(seconds/(24*3600), "day")
	case seconds >= 3600:
		return plural(seconds/3600, "hour")
	case seconds >= 60:
		return plural(seconds/60, "minute")
	}
	return plural(max(seconds, 0), "second")
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// ago is when something was, in words: 2 hours ago.
func ago(then time.Time) string { return lasting(int(time.Since(then).Seconds())) + " ago" }

// timed is a word with the time that is left, in short: high 25m.
func timed(what string, seconds int) string {
	switch {
	case seconds == 0:
		return what
	case seconds <= 90*60:
		return fmt.Sprintf("%s %dm", what, (seconds+59)/60)
	}
	return fmt.Sprintf("%s %dh", what, (seconds+1800)/3600)
}

// marked says when an orb is destroyed, if it is marked.
func marked(o runtime.Orb) string {
	if o.GCLeft == 0 {
		return ""
	}
	return timed("gc", o.GCLeft)
}
