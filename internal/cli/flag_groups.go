package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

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
		last := groups[len(groups)-1]
		if help := command.Flags().Lookup("help"); help != nil && last.Lookup("help") == nil {
			last.AddFlag(help)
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
			fmt.Fprintf(&usage, "  %s help %s\t%s\n", command.Root().Name(), name, topic.Short)
		}
		aligned := tabwriter.NewWriter(command.OutOrStderr(), 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprint(aligned, usage.String()); err != nil {
			return err
		}
		return aligned.Flush()
	})
}

// compactFlagUsages renders one line for each flag of group, with a tab before
// its description for a tabwriter to align. It leaves out the shorthand column
// and the [=true|false] suffix of pflag's own listing, which would push flags
// out of the opening bytes of a command's help.
func compactFlagUsages(group *pflag.FlagSet) string {
	var lines strings.Builder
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
		fmt.Fprintf(&lines, "  %s\t%s\n", label, usage)
	})
	return lines.String()
}
