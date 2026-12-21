package safetytest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/logging"
	"github.com/Divanshu0212/acciojob/internal/safety"
	"github.com/Divanshu0212/acciojob/internal/safety/safetytest"
)

var testSeed = safety.Seed{
	Name:         "Test Kumar",
	Phone:        "9000000001",
	AddressLine1: "Flat 302, Fakename Apartments, Sector 21",
	City:         "Bengaluru",
}

func TestCanary(t *testing.T) {
	v := safety.NewVault(testSeed)
	rec := &safetytest.Recorder{}
	log, err := logging.New(rec, "info", v.Masker())
	require.NoError(t, err)
	in := "Test Kumar: deliver to Flat 302, Fakename Apartments, Sector 21, call +91 90000 00001"
	rec.Record(`{"text":"` + v.Mask(in) + `"}`)
	log.Info("turn", "text", in)
	require.Len(t, rec.Captured(), 2)
	safetytest.AssertNoPII(t, rec.Captured(), testSeed)

	ft := &fakeTB{}
	safetytest.AssertNoPII(ft, []string{"oops Test Kumar"}, testSeed)
	assert.True(t, ft.failed)
	assert.NotEmpty(t, safetytest.Leaks([]string{"call 9000000001"}, testSeed))
	assert.Empty(t, safetytest.Leaks([]string{"call <PHONE_1>"}, testSeed))
}

type fakeTB struct {
	testing.TB
	failed bool
}

func (f *fakeTB) Helper()               {}
func (f *fakeTB) Errorf(string, ...any) { f.failed = true }
