// Command tmsfake serves the fake Dellivery TMS (internal/tms/tmsfake) on a
// port, so the server, the browser smoke test and cmd/persona can run without
// the sandbox. Same API: create a tenant with POST /v1/sandbox/tenants.
//
//	go run ./cmd/tmsfake -addr 127.0.0.1:9090 -lost 0.3
//	TMS_BASE_URL=http://127.0.0.1:9090 make dev
//
// Everything is in memory and made up: no pilot data.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/Divanshu0212/acciojob/internal/tms/tmsfake"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9090", "listen address")
	ndrs := flag.Int("ndrs", 40, "open NDRs per new tenant")
	rpm := flag.Int("rpm", 30, "requests a minute per key; negative = no limit")
	p500 := flag.Float64("p500", 0, "share of calls answered 5xx (0..1)")
	lost := flag.Float64("lost", 0, "share of writes that are applied but whose answer is lost (0..1)")
	flag.Parse()

	fake := tmsfake.New(tmsfake.Config{NDRsPerTenant: *ndrs, RPM: *rpm, Faults: tmsfake.Faults{P500: *p500, PLostResponse: *lost}})
	srv := &http.Server{Addr: *addr, Handler: fake, ReadHeaderTimeout: 5 * time.Second}
	fmt.Printf("fake TMS on http://%s\n", *addr)
	if err := srv.ListenAndServe(); err != nil {
		fmt.Fprintln(os.Stderr, "tmsfake:", err)
		os.Exit(1)
	}
}
