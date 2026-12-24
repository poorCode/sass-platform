// Command fakerouter is the thin binary wrapper around internal/testutil/fakerouter
// for the local Compose stack, E2E runs and load scripts. All scenario logic
// lives in the shared package; this binary only parses flags and serves HTTP.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/poorCode/sass-platform/backend/internal/testutil/fakerouter"
)

func main() {
	var (
		addr     = flag.String("addr", ":8083", "listen address")
		scenario = flag.String("scenario", string(fakerouter.ScenarioNonStreamOK), "scenario name")
		delay    = flag.Duration("delay", 0, "scenario latency knob")
	)
	flag.Parse()

	sc, err := fakerouter.ParseScenario(*scenario)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\navailable scenarios: %s\n", err, scenarioList())
		os.Exit(2)
	}

	h := fakerouter.New(fakerouter.Options{Scenario: sc, Delay: *delay})
	log.Printf("fakerouter listening on %s (scenario=%s delay=%s)", *addr, sc, *delay)
	if err := http.ListenAndServe(*addr, h); err != nil {
		log.Fatal(err)
	}
}

func scenarioList() string {
	names := make([]string, 0, len(fakerouter.AllScenarios()))
	for _, s := range fakerouter.AllScenarios() {
		names = append(names, string(s))
	}
	return strings.Join(names, ", ")
}
