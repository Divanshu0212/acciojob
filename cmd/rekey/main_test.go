package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestUsageNeverPrintsSecrets(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "postgres://u:dbpass@localhost/x", "OLD_APP_SECRET": "short-old-secret", "APP_SECRET": strings.Repeat("n", 40)}
	var out, errb bytes.Buffer
	if code := run(nil, func(k string) string { return env[k] }, &out, &errb); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	all := out.String() + errb.String()
	for _, s := range []string{"dbpass", "short-old-secret", env["APP_SECRET"]} {
		if strings.Contains(all, s) {
			t.Fatalf("a secret was printed: %s", all)
		}
	}
	if !strings.Contains(all, "OLD_APP_SECRET") {
		t.Fatalf("usage should name the variables: %s", all)
	}
}
