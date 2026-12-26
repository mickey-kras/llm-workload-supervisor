package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
	"github.com/mickey-kras/llm-workload-supervisor/internal/sandboxlaunch"
)

func TestExitCode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if status := exitCode([]string{"-version"}, nil, &stdout, &stderr); status != 0 || strings.TrimSpace(stdout.String()) != deployment.Release {
		t.Fatalf("version: status = %d, output = %q", status, stdout.String())
	}
	if status := exitCode(nil, nil, &stdout, &stderr); status != sandboxlaunch.ExitUsage || !strings.Contains(stderr.String(), "usage:") {
		t.Fatalf("no arguments: status = %d, error = %q", status, stderr.String())
	}
}

func TestMainExitsWithTheStatus(t *testing.T) {
	arguments := os.Args
	t.Cleanup(func() { os.Args, exit = arguments, os.Exit })
	status := -1
	os.Args, exit = []string{"llm-sandbox-launch", "-version"}, func(code int) { status = code }
	main()
	if status != 0 {
		t.Fatalf("status = %d", status)
	}
}
