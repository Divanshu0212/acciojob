package logging

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A stand-in for the real PII masker.
func fakeMask(s string) string {
	return strings.ReplaceAll(s, "9876543210", "<PHONE_1>")
}

func decode(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &m))
	return m
}

type stringer struct{}

func (stringer) String() string { return "call 9876543210" }

func TestMaskingHandler(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, "debug", fakeMask)
	require.NoError(t, err)

	log = log.With("pre", "phone 9876543210").WithGroup("g")
	log.Info("customer 9876543210 replied",
		"text", "my number is 9876543210",
		"n", 42,
		"err", errors.New("tms rejected 9876543210"),
		"s", stringer{},
		slog.Group("nested", "deep", "9876543210", slog.Group("deeper", "x", "9876543210")),
	)

	out := buf.String()
	assert.NotContains(t, out, "9876543210")
	m := decode(t, &buf)
	assert.Equal(t, "customer <PHONE_1> replied", m["msg"])
	assert.Equal(t, "phone <PHONE_1>", m["pre"])
	g := m["g"].(map[string]any)
	assert.Equal(t, "my number is <PHONE_1>", g["text"])
	assert.EqualValues(t, 42, g["n"])
	assert.Equal(t, "tms rejected <PHONE_1>", g["err"])
	assert.Equal(t, "call <PHONE_1>", g["s"])
	nested := g["nested"].(map[string]any)
	assert.Equal(t, "<PHONE_1>", nested["deep"])
	assert.Equal(t, "<PHONE_1>", nested["deeper"].(map[string]any)["x"])
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, "warn", fakeMask)
	require.NoError(t, err)
	log.Info("hidden")
	assert.Empty(t, buf.String())
	log.Warn("shown")
	assert.Contains(t, buf.String(), "shown")

	_, err = New(&buf, "loud", nil)
	assert.Error(t, err)
}

type lazy struct{}

func (lazy) LogValue() slog.Value { return slog.StringValue("lazy 9876543210") }

func TestLogValuerResolved(t *testing.T) {
	var buf bytes.Buffer
	log, err := New(&buf, "info", fakeMask)
	require.NoError(t, err)
	log.Info("x", "v", lazy{})
	assert.NotContains(t, buf.String(), "9876543210")
}
