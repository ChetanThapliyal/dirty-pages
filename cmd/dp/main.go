// Command dp is the part of Dirty Pages inside the job VM. A job uses `dp split`; the controller uses the rest.
// See docs/protocol.md, sections 2 and 3.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/ChetanThapliyal/dirty-pages/internal/wire"
)

const usage = `usage: dp split [--copies N] [--timeout 30m] [--env NAME]... [--files PATH]... -- COMMAND [ARGUMENT]...

Copies the machine this job runs in, memory and disk, and runs COMMAND once in each copy.
{index} (from 1) and {total} in the command are replaced; DP_INDEX and DP_TOTAL are set too.
Copies cannot reach the network. The step fails if any copy fails.
Files that match a PATH, such as 'reports/*.xml', come back to dp-files/1, dp-files/2 and so on. --into names another folder.

Exit codes: 0 every copy passed, 1 one did not, 2 wrong arguments, 3 no split was made.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "split":
		return split(args[1:], socketPath, os.Environ(), stdout, stderr)
	case "agent":
		if err := serveAgent(os.Stdin, stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "dp agent:", err)
			return 1
		}
		return 0
	case "freeze":
		return answer(stdout, func() error { return freeze(args[1:]) })
	case "thaw":
		return answer(stdout, thaw)
	case "clean-copy":
		return answer(stdout, cleanCopy)
	case "pack":
		if err := pack(args[1:], stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "dp: the files could not be sent:", err)
			return 1
		}
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	fmt.Fprint(stderr, usage)
	return 2
}

// answer runs a command of the controller's and prints its one line.
func answer(stdout io.Writer, do func() error) int {
	result := wire.Event{Type: "ok"}
	code := 0
	if err := do(); err != nil {
		result, code = wire.Event{Type: "error", Error: err.Error()}, 1
	}
	line, _ := wire.Line(result)
	_, _ = stdout.Write(line)
	return code
}
