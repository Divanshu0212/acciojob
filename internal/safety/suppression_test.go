package safety

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPhoneHash(t *testing.T) {
	const secret = "test-secret"
	base := PhoneHash("9000000001", secret)
	assert.Len(t, base, 64)
	for _, p := range []string{"+91 90000 00001", "91-9000000001", "09000000001", "९००००००००१", " 9000-000-001 "} {
		assert.Equal(t, base, PhoneHash(p, secret), p)
	}
	assert.NotEqual(t, base, PhoneHash("9000000002", secret))
	assert.NotEqual(t, base, PhoneHash("9000000001", "other-secret"))
	assert.Equal(t, "9000000001", NormalizePhone("+91 90000 00001"))
	assert.Equal(t, "12345", NormalizePhone("12-345"))
}

type errSuppressor struct{}

func (errSuppressor) IsSuppressed(context.Context, string, string) (bool, error) {
	return false, errors.New("db down")
}

func TestCanSend(t *testing.T) {
	ctx := context.Background()
	s := NewMemorySuppressor()
	h := PhoneHash("9000000001", "k")
	other := PhoneHash("9000000002", "k")

	require.NoError(t, CanSend(ctx, s, h, "DLVTEST0001"))

	s.Suppress(other, "DLVTEST0002")
	assert.ErrorIs(t, CanSend(ctx, s, other, "DLVTEST0002"), ErrSuppressed)
	assert.NoError(t, CanSend(ctx, s, other, "DLVTEST0003"), "awb-scoped suppression")

	s.Suppress(h, "") // STOP: phone-wide
	assert.ErrorIs(t, CanSend(ctx, s, h, "DLVTEST0001"), ErrSuppressed)
	assert.ErrorIs(t, CanSend(ctx, s, h, "ANY-OTHER-AWB"), ErrSuppressed)
	assert.ErrorIs(t, CanSend(ctx, s, h, ""), ErrSuppressed)

	// Fail closed.
	assert.ErrorIs(t, CanSend(ctx, nil, h, "x"), ErrNoSuppressor)
	assert.ErrorIs(t, CanSend(ctx, s, "", "x"), ErrNoRecipient)
	assert.ErrorIs(t, CanSend(ctx, errSuppressor{}, h, "x"), ErrSuppressCheck)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	err := CanSend(cctx, s, PhoneHash("9000000003", "k"), "x")
	assert.ErrorIs(t, err, ErrSuppressCheck)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestMemorySuppressorConcurrent(t *testing.T) {
	s := NewMemorySuppressor()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); s.Suppress("h", "") }()
		go func() { defer wg.Done(); _, _ = s.IsSuppressed(context.Background(), "h", "a") }()
	}
	wg.Wait()
	ok, err := s.IsSuppressed(context.Background(), "h", "a")
	require.NoError(t, err)
	assert.True(t, ok)
}
