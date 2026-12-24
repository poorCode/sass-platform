// Command migrate runs database migrations and catalog seeding. The migration
// engine and SQL files arrive with IMP-02; this skeleton only fixes the
// command shape used by the Makefile and, later, the Helm pre-upgrade hook.
package main

import (
	"fmt"
	"os"

	"github.com/poorCode/sass-platform/backend/internal/dbtest"
)

func main() {
	sub := ""
	if len(os.Args) > 1 {
		sub = os.Args[1]
	}
	switch sub {
	case "migrate":
		fmt.Printf("migrate: no migration files yet (introduced by IMP-02); database target %s\n", dbtest.DatabaseURL())
	case "seed-catalog":
		fmt.Fprintln(os.Stderr, "seed-catalog: not implemented yet (introduced by IMP-02)")
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "usage: migrate [migrate|seed-catalog]")
		os.Exit(2)
	}
}
