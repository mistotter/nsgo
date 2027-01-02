//go:build !darwin && !linux

package main

import (
	"context"
	"io"
	"os/exec"
)

func runIsolatedSessionCommand(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd.Run()
}
