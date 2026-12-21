package clock

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestIST(t *testing.T) {
	_, off := time.Date(2026, 12, 22, 0, 0, 0, 0, IST).Zone()
	assert.Equal(t, 5*3600+1800, off)
}

func TestFake(t *testing.T) {
	start := time.Date(2026, 12, 21, 23, 59, 0, 0, IST)
	f := NewFake(start)
	assert.Equal(t, start, f.Now())
	assert.Equal(t, time.Tuesday, f.Advance(2*time.Minute).Weekday())

	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() { f.Advance(time.Second); _ = f.Now() })
	}
	wg.Wait()
	assert.Equal(t, start.Add(2*time.Minute+50*time.Second), f.Now())

	f.Set(start)
	assert.Equal(t, start, f.Now())
}

func TestReal(t *testing.T) {
	assert.WithinDuration(t, time.Now(), Real{}.Now(), time.Second)
}
