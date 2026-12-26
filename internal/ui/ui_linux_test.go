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
  "matched_sessions": 0,
  "omitted_sessions": 0,
  "period": {
    "since": null,
    "until": null
  },
  "requested_ids": [],
  "searched_sessions": 0,
  "sessions": []
}
`
	if got := output.String(); got != want {
		t.Errorf("JSON = %q, want %q", got, want)
	}

	output.Reset()
	if err := WriteSessionSearchJSON(output, session.SearchReport{Complete: true}); err != nil {
		t.Fatal(err)
	}
	const wantSearch = `{
  "complete": true,
  "has_more": false,
  "matched_hits": 0,
  "matched_sessions": 0,
  "next_cursor": null,
  "period": {
    "since": null,
    "until": null
  },
  "remaining_sessions": 0,
  "requested_ids": [],
  "searched_sessions": 0,
  "sessions": [],
  "sources": []
}
`
	if got := output.String(); got != wantSearch {
		t.Errorf("search JSON = %q, want %q", got, wantSearch)
	}
}
