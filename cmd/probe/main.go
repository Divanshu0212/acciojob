// Command probe re-runs the §1.1 TMS sandbox probes against your own tenant
// and writes fixtures (docs/PLANNING.md §1.1). Placeholder until implemented.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "probe: not implemented yet (see docs/PLANNING.md §1.1)")
	os.Exit(2)
}
