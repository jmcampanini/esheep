// Package main owns the esheep process boundary.
package main

import (
	"os"
	"runtime/debug"

	"github.com/jmcampanini/esheep/internal/cli"
)

const defaultGCPercent = 400

func main() {
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(defaultGCPercent)
	}
	os.Exit(cli.Execute())
}
