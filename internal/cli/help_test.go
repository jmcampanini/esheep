package cli

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jmcampanini/esheep/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const helpColumns = 80

var helpTopicNames = []string{"exit-codes", "filters", "harnesses", "origin", "output", "read", "search"}

// Agents often read only the first 2 KB of a command's help, so every flag of
// the session commands has to be listed there, and the whole text stays short.
func TestSessionCommandHelpLeadsWithEveryFlag(t *testing.T) {
	const previewBytes = 2048
	for name, maxBytes := range map[string]int{"list": 3500, "read": 3500, "search": 4500} {
		t.Run(name, func(t *testing.T) {
			command, _, err := newRootCommand(config.Load).Find([]string{"sessions", name})
			if err != nil {
				t.Fatal(err)
			}
			_, help, _ := runCommand(t, loadNeverCalled(t), "sessions", name, "--help")
			if len(help) > maxBytes {
				t.Errorf("help is %d bytes, over %d", len(help), maxBytes)
			}
			preview := help[:min(previewBytes, len(help))]
			command.LocalFlags().VisitAll(func(flag *pflag.Flag) {
				listing := regexp.MustCompile(`(?m)^ +(-\w, )?--` + flag.Name + ` .*\n`)
				if count := len(listing.FindAllString(help, -1)); count != 1 {
					t.Errorf("--%s is listed %d times, want once in one flag group", flag.Name, count)
				}
				if !listing.MatchString(preview) {
					t.Errorf("--%s is not listed within the first %d bytes", flag.Name, previewBytes)
				}
			})
		})
	}
}

func TestSessionTopicsDocumentClassificationAndRelationshipScope(t *testing.T) {
	for _, test := range []struct {
		topic     *cobra.Command
		contracts []string
	}{
		{topic: newSearchTopic(), contracts: []string{`"call_id"`, `"parent_call_id"`, "multiple results", "never by adjacency", "relationship is unknown"}},
		{topic: newOutputTopic(), contracts: []string{`"kind"`, `"origin"`, `"call_id"`, `"parent_call_id"`, "'esheep help origin'", "'esheep help search'"}},
	} {
		for _, contract := range test.contracts {
			if !strings.Contains(test.topic.Long, contract) {
				t.Errorf("%s topic missing classification contract %q", test.topic.Name(), contract)
			}
		}
	}
}

func TestSessionsHelpPointsAtEveryTopic(t *testing.T) {
	_, help, _ := runCommand(t, loadNeverCalled(t), "sessions", "--help")
	for _, topic := range helpTopicNames {
		if !strings.Contains(help, "  esheep help "+topic+" ") {
			t.Errorf("sessions help does not point at topic %s", topic)
		}
	}
}

func TestOriginTopicDocumentsEveryConvention(t *testing.T) {
	help := newOriginTopic().Long
	for _, contract := range []string{
		"The two are independent", "A recorded origin is never replaced", `"convention"`,
		"t3-delegate, subagent", "Act as the <role> sub-agent for this task.",
		"t3-agent-thread, agent", `[T3 Code: the agent in T3 thread "<id>" sent this message, not the`,
		"t3-scheduled-task, automation", `[T3 Code: scheduled task "<id>" sent this prompt, not the user typing`,
		"pi-subagent-task, subagent", "# Your task", "reported back to the caller as your result.",
	} {
		if !strings.Contains(help, contract) {
			t.Errorf("origin topic missing %q", contract)
		}
	}
}

func TestEveryCommandHelpMeetsTheBaseline(t *testing.T) {
	root := newRootCommand(config.Load)

	var assertHelp func(*cobra.Command)
	assertHelp = func(command *cobra.Command) {
		path := command.CommandPath()
		if command.Short == "" {
			t.Errorf("%s: no short help", path)
		}
		if command.Long == "" {
			t.Errorf("%s: no long description", path)
		}

		operands := strings.Fields(path)[1:]
		code, help, stderr := runCommand(t, loadNeverCalled(t), append(operands, "--help")...)
		if code != 0 || stderr != "" {
			t.Errorf("%s --help: exit %d, stderr = %q", path, code, stderr)
		}
		for _, line := range strings.Split(help, "\n") {
			if width := utf8.RuneCountInString(line); width > helpColumns {
				t.Errorf("%s --help: line is %d columns, over %d: %q", path, width, helpColumns, line)
			}
		}

		if isHelpTopic(command) {
			_, direct, _ := runCommand(t, loadNeverCalled(t), operands...)
			_, viaHelp, _ := runCommand(t, loadNeverCalled(t), append([]string{"help"}, operands...)...)
			if direct != help {
				t.Errorf("%s: direct invocation prints text other than its help:\n%s", path, direct)
			}
			if viaHelp != help {
				t.Errorf("help %s: prints text other than the topic's help:\n%s", strings.Join(operands, " "), viaHelp)
			}
		}

		for _, child := range command.Commands() {
			assertHelp(child)
		}
	}

	assertHelp(root)
}

func TestHelpRejectsUnknownOperands(t *testing.T) {
	for _, operands := range [][]string{{"missing"}, {"sessions", "missing"}, {"sessions", "list", "extra"}} {
		t.Run(strings.Join(operands, "/"), func(t *testing.T) {
			code, stdout, stderr := runCommand(t, loadNeverCalled(t), append([]string{"help"}, operands...)...)

			if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "esheep: unknown help topic ") || strings.Count(stderr, "\n") != 1 {
				t.Fatalf("help result: exit=%d stdout=%q stderr=%q, want one usage diagnostic", code, stdout, stderr)
			}
		})
	}
}

func TestRootHelpSeparatesTopicsFromCommands(t *testing.T) {
	code, help, stderr := runCommand(t, loadNeverCalled(t), "--help")
	if code != 0 || stderr != "" {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	commands, topics, found := strings.Cut(help, "Help topics:\n")
	if !found || !strings.Contains(commands, "Commands:\n") {
		t.Fatalf("root help does not group commands and topics:\n%s", help)
	}
	for _, topic := range helpTopicNames {
		if entry := "\n  " + topic + " "; !strings.Contains("\n"+topics, entry) || strings.Contains(commands, entry) {
			t.Errorf("root help does not list %s only among topics:\n%s", topic, help)
		}
	}
}

func TestHelpCompletesCommandsAndTopics(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want []string
	}{
		{name: "root", args: []string{""}, want: append([]string{"sessions", "help"}, helpTopicNames...)},
		{name: "group", args: []string{"sessions", ""}, want: []string{"list", "read", "search"}},
		{name: "prefix", args: []string{"sessions", "se"}, want: []string{"search"}},
		{name: "unknown", args: []string{"unknown", ""}},
		{name: "leaf", args: []string{"sessions", "list", ""}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"__complete", "help"}, test.args...)
			code, stdout, stderr := runCommand(t, loadNeverCalled(t), args...)
			if code != 0 || !strings.HasSuffix(stdout, ":4\n") {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q, want no file completion", code, stdout, stderr)
			}
			for _, name := range test.want {
				if !strings.Contains(stdout, name+"\t") {
					t.Errorf("stdout = %q, want completion for %s", stdout, name)
				}
			}
			if len(test.want) == 0 && stdout != ":4\n" {
				t.Errorf("stdout = %q, want no suggestions", stdout)
			}
		})
	}
}

// loadNeverCalled fails the test if a command loads configuration while
// printing help.
func loadNeverCalled(t *testing.T) configLoader {
	t.Helper()
	return func(config.LoadOptions) (config.LoadResult, error) {
		t.Error("help loaded configuration")
		return config.LoadResult{}, errors.New("help loaded configuration")
	}
}

func TestSessionCommandHelpRendersTwiceOnOneTree(t *testing.T) {
	command, _, err := newRootCommand(config.Load).Find([]string{"sessions", "list"})
	if err != nil {
		t.Fatal(err)
	}
	command.InitDefaultHelpFlag()
	first := command.UsageString()
	if second := command.UsageString(); second != first || !strings.Contains(first, "-h, --help") {
		t.Errorf("second usage differs from the first or lacks the help flag:\n%s", second)
	}
}
