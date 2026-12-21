package brands_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Divanshu0212/acciojob/internal/brands"
	"github.com/Divanshu0212/acciojob/internal/store"
	"github.com/Divanshu0212/acciojob/internal/testutil"
)

func TestDefaultsParse(t *testing.T) {
	def, all, err := brands.Defaults()
	require.NoError(t, err)
	require.Equal(t, brands.DefaultName, def.Brand)
	require.Len(t, all, 10)
	names := map[string]brands.Config{}
	for _, c := range all {
		names[c.Brand] = c
		require.NoError(t, c.Validate())
		require.NotEmpty(t, c.OpsContact)
		require.True(t, c.AgentEnabled)
		require.Equal(t, def.AllowedActions, c.AllowedActions)
	}
	for _, n := range []string{"The Souled Store", "Bombay Shaving Co", "boAt", "Lenskart Lite", "Sugar Cosmetics",
		"Snitch", "Wakefit", "Bewakoof", "Plum", "Mamaearth"} {
		require.Contains(t, names, n)
	}
	require.Equal(t, "formal", names["Wakefit"].Tone)
	require.NotNil(t, names["Wakefit"].EscalateIfCODAbove)
	s, e, ok := def.ContactWindow()
	require.True(t, ok)
	require.Less(t, s, e)
}

func TestValidation(t *testing.T) {
	def, _, _ := brands.Defaults()
	bad := def
	bad.Tone = "sarcastic"
	require.Error(t, bad.Validate())
	bad = def
	bad.AllowedActions = []string{"refund"}
	require.Error(t, bad.Validate())
	bad = def
	bad.QuietHours.Start = "25:00"
	require.Error(t, bad.Validate())
	_, err := brands.DecodeJSON([]byte(`{"brand":"X","tone":"warm","languages":["en"],"autonomy":"auto","ops_contact":"x","bogus":1}`))
	require.Error(t, err)
	c, err := brands.DecodeJSON([]byte(`{"brand":"X","tone":"warm","languages":["en"],"autonomy":"auto","ops_contact":"x"}`))
	require.NoError(t, err)
	require.True(t, c.Allows("rto"))
}

func TestSeedGetFallback(t *testing.T) {
	pool, _ := testutil.NewPostgres(t)
	ctx := context.Background()
	svc, err := brands.NewService(store.New(pool), nil)
	require.NoError(t, err)
	n, err := svc.Seed(ctx)
	require.NoError(t, err)
	require.Equal(t, 11, n)
	n, err = svc.Seed(ctx)
	require.NoError(t, err)
	require.Zero(t, n)

	c, err := svc.Get(ctx, "Wakefit")
	require.NoError(t, err)
	require.Equal(t, "formal", c.Tone)
	u, err := svc.Get(ctx, "Unknown Brand")
	require.NoError(t, err)
	require.Equal(t, "Unknown Brand", u.Brand)
	require.Equal(t, "warm", u.Tone)

	c.Autonomy = brands.AutonomyApproveWrites
	_, err = svc.Put(ctx, c, "ops:ritu")
	require.NoError(t, err)
	c2, _ := svc.Get(ctx, "Wakefit")
	require.Equal(t, brands.AutonomyApproveWrites, c2.Autonomy)
	all, err := svc.List(ctx)
	require.NoError(t, err)
	require.Len(t, all, 11)
}
