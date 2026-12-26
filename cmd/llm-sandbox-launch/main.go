// llm-sandbox-launch starts a managed vLLM command in its artifact sandbox.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
	"github.com/mickey-kras/llm-workload-supervisor/internal/sandboxlaunch"
)

// exit is a variable only so a test can run main.
var exit = os.Exit

func main() {
	exit(exitCode(os.Args[1:], os.Environ(), os.Stdout, os.Stderr))
}

func exitCode(args, environment []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "-version" {
		fmt.Fprintln(stdout, deployment.Release)
		return 0
	}
	return sandboxlaunch.New(stderr).Main(args, environment)
}
