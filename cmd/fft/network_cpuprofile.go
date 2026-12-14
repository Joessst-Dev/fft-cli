package main

import (
	"fmt"
	"os"
	"runtime/pprof"

	"github.com/spf13/cobra"
)

// cpuProfileFlag adds the hidden --cpuprofile to a command and is its value.
//
// It is hidden because it is a way for someone to report a slow run without a
// rebuilt binary, not part of the surface a user is meant to build on: a
// profile names fft's own functions, which are no contract.
func cpuProfileFlag(cmd *cobra.Command) *string {
	path := new(string)
	cmd.Flags().StringVar(path, "cpuprofile", "", "Write a CPU profile of this run to this file, for 'go tool pprof'")
	_ = cmd.Flags().MarkHidden("cpuprofile")
	return path
}

// startCPUProfile profiles the rest of the run into path, and is what ends it.
// With no path it does nothing, and the stop it returns is harmless to call.
//
// The profile is written to the file and told about on stderr only: stdout is
// the command's data.
func startCPUProfile(deps *Deps, path string) (stop func(), err error) {
	if path == "" {
		return func() {}, nil
	}
	// Owner only, as the other files fft writes about a tenant's network.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create --cpuprofile %s: %w", path, err)
	}
	if err := pprof.StartCPUProfile(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("start --cpuprofile: %w", err)
	}
	return func() {
		pprof.StopCPUProfile()
		if err := file.Close(); err != nil {
			deps.Printer.Warnf("write --cpuprofile %s: %v", path, err)
			return
		}
		deps.Printer.Notef("CPU profile written to %s.", path)
	}, nil
}
