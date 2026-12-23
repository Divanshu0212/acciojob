// Command rekey rotates APP_SECRET without losing data: it re-encrypts the
// stored TMS keys and re-hashes the phone opt-outs, in one transaction.
//
// Stop the server first, then:
//
//	export DATABASE_URL=... OLD_APP_SECRET=... APP_SECRET=...   # old and new
//	go run ./cmd/rekey            # dry run: counts only, changes nothing
//	go run ./cmd/rekey -apply
//
// Secrets are read from the environment only and never printed. Exit status:
// 0 done (or the dry run found no problem), 1 a row cannot be moved and
// nothing was changed, 2 wrong usage or a database error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Divanshu0212/acciojob/internal/rekey"
	"github.com/Divanshu0212/acciojob/internal/safety"
)

// minSecret is the length config.Load asks for.
const minSecret = 32

func main() { os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr)) }

func run(args []string, env func(string) string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("rekey", flag.ContinueOnError)
	fl.SetOutput(stderr)
	apply := fl.Bool("apply", false, "write the changes (default: dry run)")
	timeout := fl.Duration("timeout", 2*time.Minute, "overall time limit")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	db, from, to := env("DATABASE_URL"), env("OLD_APP_SECRET"), env("APP_SECRET")
	if db == "" || len(from) < minSecret || len(to) < minSecret {
		fmt.Fprintf(stderr, "rekey: set DATABASE_URL, OLD_APP_SECRET and APP_SECRET (the new one), secrets of at least %d characters\n", minSecret)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	pool, err := pgxpool.New(ctx, db)
	if err != nil {
		fmt.Fprintln(stderr, "rekey: DATABASE_URL is not usable") // the error may quote the URL
		return 2
	}
	defer pool.Close()
	rep, err := rekey.Run(ctx, pool, from, to, *apply)
	if err != nil && !errors.Is(err, rekey.ErrBlocked) {
		fmt.Fprintln(stderr, safety.LogMasker()(err.Error()))
		return 2
	}
	fmt.Fprintf(stdout, "TMS keys:  %d to move, %d already moved, %d unreadable\n", rep.Tenants, rep.TenantsDone, rep.TenantsUnreadable)
	fmt.Fprintf(stdout, "Opt-outs:  %d to move, %d already moved, %d kept by AWB only, %d would be lost\n", rep.OptOuts, rep.OptOutsDone, rep.OptOutsByAWB, rep.OptOutsLost)
	switch {
	case err != nil:
		fmt.Fprintln(stdout, "Nothing was changed: the unreadable or lost rows need the right OLD_APP_SECRET.")
		return 1
	case rep.Applied:
		fmt.Fprintln(stdout, "Done. Start the server with the new APP_SECRET.")
	default:
		fmt.Fprintln(stdout, "Dry run, nothing was changed. Run again with -apply.")
	}
	return 0
}
