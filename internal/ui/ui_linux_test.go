package ui

import (
	"bytes"
	"os"
	"testing"

	"github.com/jmcampanini/esheep/internal/session"
)

type terminalBuffer struct {
	bytes.Buffer
	terminal *os.File
}

func (b *terminalBuffer) Fd() uintptr { return b.terminal.Fd() }

func TestSessionJSONStaysIndentedOnTerminalWithoutColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	terminal, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	output := &terminalBuffer{terminal: terminal}

	if err := WriteSessionListJSON(output, session.ListReport{Complete: true}); err != nil {
		t.Fatal(err)
	}

	const want = `{
  "complete": true,
  "period": {
    "since": null,
    "until": null
  },
  "sessions": []
}
`
	if got := output.String(); got != want {
		t.Errorf("JSON = %q, want %q", got, want)
	}
}
