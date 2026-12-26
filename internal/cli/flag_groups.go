package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// newFlagGroup returns an empty group of flags that help lists under title,
// in registration order.
func newFlagGroup(title string) *pflag.FlagSet {
	group := pflag.NewFlagSet(title, pflag.ContinueOnError)
	group.SortFlags = false
	return group
}

// addFlagGroups registers the flags of every group on command and makes its
// help list them, group by group, directly after the usage line. The help
// flag joins the last group once cobra has registered it. Global flags,
// examples, and pointers to the named help topics follow.
func addFlagGroups(command *cobra.Command, topics []string, groups ...*pflag.FlagSet) {
	for _, group := range groups {
		command.Flags().AddFlagSet(group)
	}
	command.SetUsageFunc(func(command *cobra.Command) error {
		if help := command.Flags().Lookup("help"); help != nil {
			groups[len(groups)-1].AddFlag(help)
		}
		var usage strings.Builder
		fmt.Fprintf(&usage, "Usage:\n  %s\n", command.UseLine())
		for _, group := range groups {
			fmt.Fprintf(&usage, "\n%s:\n%s", group.Name(), compactFlagUsages(group))
		}
		fmt.Fprintf(&usage, "\nGlobal Flags:\n%s", command.InheritedFlags().FlagUsagesWrapped(80))
		fmt.Fprintf(&usage, "\nExamples:\n%s\n\nReference:\n", command.Example)
		for _, name := range topics {
			topic, _, err := command.Root().Find([]string{name})
			if err != nil {
				return err
			}
			fmt.Fprintf(&usage, "  %s help %-10s  %s\n", command.Root().Name(), name, topic.Short)
		}
		_, err := fmt.Fprint(command.OutOrStderr(), usage.String())
		return err
	})
}

// compactFlagUsages renders one line for each flag of group. It leaves out
// the shorthand column and the [=true|false] suffix of pflag's own listing,
// which would push flags out of the opening bytes of a command's help.
func compactFlagUsages(group *pflag.FlagSet) string {
	type entry struct{ label, usage string }
	var entries []entry
	width := 0
	group.VisitAll(func(flag *pflag.Flag) {
		label := "--" + flag.Name
		if flag.Shorthand != "" {
			label = "-" + flag.Shorthand + ", " + label
		}
		value, usage := pflag.UnquoteUsage(flag)
		if value != "" {
			label += " " + value
		}
		switch flag.DefValue {
		case "", "0", "false", "[]":
		default:
			usage += fmt.Sprintf(" (default %s)", flag.DefValue)
		}
		entries = append(entries, entry{label: label, usage: usage})
		width = max(width, len(label))
	})

	var lines strings.Builder
	for _, entry := range entries {
		fmt.Fprintf(&lines, "  %-*s  %s\n", width, entry.label, entry.usage)
	}
	return lines.String()
}
