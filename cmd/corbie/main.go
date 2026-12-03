// Command corbie is the one binary: what a process does is set by the
// roles it is started with.
package main

import (
	"os"

	"github.com/zummed/corbie/client/cli"
	"github.com/zummed/corbie/role"

	_ "github.com/zummed/corbie/machine/agent"
	_ "github.com/zummed/corbie/machine/flow"
	_ "github.com/zummed/corbie/machine/statechart"
	_ "github.com/zummed/corbie/plugin/bundled"
)

func main() {
	role.Main()
	os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, ui...))
}
