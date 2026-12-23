package config

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	envExamplePath = "../../deploy/env.prod.example"
	renderPath     = "../../render.yaml"
)

// envVars lists every environment variable t reads.
func envVars(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			out = append(out, envVars(f.Type)...)
			continue
		}
		if name, _, _ := strings.Cut(f.Tag.Get("env"), ","); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// The production env template lists every variable, holds no secret, and is
// valid once deploy/vm-up.sh has filled the blanks.
func TestProdEnvExample(t *testing.T) {
	environ := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^([A-Z0-9_]+)=(.*)$`).FindAllStringSubmatch(readFile(t, envExamplePath), -1) {
		environ[m[1]] = m[2]
	}
	for _, v := range envVars(reflect.TypeFor[Config]()) {
		assert.Contains(t, environ, v, "add %s to deploy/env.prod.example", v)
	}
	secrets := []string{"DATABASE_URL", "APP_SECRET", "OPS_USERS", "TMS_API_KEY", "WEBHOOK_SECRET", "POSTGRES_PASSWORD",
		"ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GEMINI_API_KEYS", "GROQ_API_KEY", "GROQ_API_KEYS", "TELEGRAM_BOT_TOKEN"}
	for _, v := range secrets {
		assert.Empty(t, environ[v], "%s must stay blank in the template", v)
	}

	environ["DATABASE_URL"] = "postgres://ndr:x@postgres:5432/ndr"
	environ["APP_SECRET"] = strings.Repeat("a", 64)
	environ["WEBHOOK_SECRET"] = strings.Repeat("b", 48)
	environ["OPS_USERS"] = "lead:lead:x,ops:ops:y"
	cfg, err := LoadFrom(environ)
	require.NoError(t, err)
	assert.True(t, cfg.EvalHooks, "the graded deployment needs the test hooks")
	assert.False(t, cfg.IngestAutostart, "a deployment must not contact customers on its own")
}

// A misspelt name in render.yaml would be ignored silently by the server.
func TestRenderBlueprintUsesKnownVariables(t *testing.T) {
	known := append(envVars(reflect.TypeFor[Config]()), "PORT") // PORT is read by Render's proxy
	keys := regexp.MustCompile(`(?m)^\s*- key: (\S+)`).FindAllStringSubmatch(readFile(t, renderPath), -1)
	require.NotEmpty(t, keys)
	for _, k := range keys {
		assert.Contains(t, known, k[1])
	}
}
