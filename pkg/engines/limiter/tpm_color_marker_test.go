package limiter

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infinigence/octollm/pkg/octollm"
)

// closeResponse consumes and closes resp, which triggers the TPM record.
func closeResponse(t *testing.T, resp *octollm.Response) {
	t.Helper()
	if resp.Stream != nil {
		for range resp.Stream.Chan() {
		}
		resp.Stream.Close()
		return
	}
	if resp.Body != nil {
		require.NoError(t, resp.Body.Close())
	}
}

// capturePriorityEngine records the priority it sees under ns, then delegates to next.
type capturePriorityEngine struct {
	ns       string
	next     octollm.Engine
	priority int
	ok       bool
	calls    int
}

func (c *capturePriorityEngine) Process(req *octollm.Request) (*octollm.Response, error) {
	c.calls++
	c.priority, c.ok = priorityFromNamespace(req.Context(), c.ns)
	return c.next.Process(req)
}

func TestTPMMarkerPriority(t *testing.T) {
	tests := []struct {
		name     string
		rates    []int
		tpm      int64
		want     int
		wantDeny bool
	}{
		{"idle tenant gets highest", []int{1000, 600, 300}, 0, 2, false},
		{"just below first band", []int{1000, 600, 300}, 999, 2, false},
		{"second band", []int{1000, 600, 300}, 1000, 1, false},
		{"just below second band", []int{1000, 600, 300}, 1599, 1, false},
		{"third band", []int{1000, 600, 300}, 1600, 0, false},
		{"just below total", []int{1000, 600, 300}, 1899, 0, false},
		{"total used up", []int{1000, 600, 300}, 1900, 0, true},
		{"zero lower bands", []int{3, 0, 0}, 2, 2, false},
		{"zero lower bands used up", []int{3, 0, 0}, 3, 0, true},
		{"zero top band skipped", []int{0, 5}, 0, 0, false},
		{"zero only band rejects", []int{0}, 0, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tpmMarkerPriority(tt.rates, tt.tpm)
			assert.Equal(t, !tt.wantDeny, ok)
			if !tt.wantDeny {
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestNewTPMColorMarkerEngine_Validation(t *testing.T) {
	_, client := newTPMTestRedis(t)
	next := &nextStubEngine{}

	_, err := NewTPMColorMarkerEngine(client, "k", []int{1}, "ns", nil)
	assert.Error(t, err)

	_, err = NewTPMColorMarkerEngine(nil, "k", []int{1}, "ns", next)
	assert.Error(t, err)

	e, err := NewTPMColorMarkerEngine(nil, "k", nil, "ns", next)
	require.NoError(t, err)
	assert.Nil(t, e.rates)

	e, err = NewTPMColorMarkerEngine(client, "k", []int{5, -1, 2}, "ns", next)
	require.NoError(t, err)
	assert.Equal(t, []int{5, 0, 2}, e.rates)
}

func TestTPMColorMarker_PassThroughWithoutRates(t *testing.T) {
	capture := &capturePriorityEngine{ns: "ns", next: usageEngine(10, false)}
	e, err := NewTPMColorMarkerEngine(nil, "k", nil, "ns", capture)
	require.NoError(t, err)

	req := newLimiterTestRequest(t)
	resp, err := e.Process(req)
	require.NoError(t, err)
	closeResponse(t, resp)

	assert.Equal(t, 1, capture.calls)
	assert.False(t, capture.ok)
	p, _ := GetMarkerPriority(req)
	a, _ := GetMarkerAction(req)
	assert.Equal(t, 0, p)
	assert.Equal(t, ColorActionAllow, a)
}

func TestTPMColorMarker_MarksPriorityAndRecordsUsage(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%v", stream), func(t *testing.T) {
			_, client := newTPMTestRedis(t)
			mustRecordTPM(t, client, "tenant", 1200)

			capture := &capturePriorityEngine{ns: "ns", next: usageEngine(42, stream)}
			e, err := NewTPMColorMarkerEngine(client, "tenant", []int{1000, 600, 300}, "ns", capture)
			require.NoError(t, err)

			req := newLimiterTestRequest(t)
			resp, err := e.Process(req)
			require.NoError(t, err)

			assert.True(t, capture.ok)
			assert.Equal(t, 1, capture.priority)
			p, _ := GetMarkerPriority(req)
			a, _ := GetMarkerAction(req)
			assert.Equal(t, 1, p)
			assert.Equal(t, ColorActionAllow, a)

			// Usage is recorded only once the response is closed.
			assert.Equal(t, int64(1200), mustReadTPM(t, client, "tenant"))
			closeResponse(t, resp)
			assert.Equal(t, int64(1242), mustReadTPM(t, client, "tenant"))
		})
	}
}

func TestTPMColorMarker_RejectsWhenEveryBandUsedUp(t *testing.T) {
	_, client := newTPMTestRedis(t)
	mustRecordTPM(t, client, "tenant", 1900)

	next := &nextStubEngine{}
	e, err := NewTPMColorMarkerEngine(client, "tenant", []int{1000, 600, 300}, "ns", next)
	require.NoError(t, err)

	req := newLimiterTestRequest(t)
	resp, err := e.Process(req)
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, ErrTPMRateLimitReached)
	assert.ErrorIs(t, err, ErrRateLimitReached)
	assert.Equal(t, 0, next.callCount)

	a, _ := GetMarkerAction(req)
	assert.Equal(t, ColorActionDeny, a)
}

func TestTPMColorMarker_NoRecordOnNextError(t *testing.T) {
	mr, client := newTPMTestRedis(t)
	boom := errors.New("boom")
	e, err := NewTPMColorMarkerEngine(client, "tenant", []int{100}, "ns", &nextStubEngine{err: boom})
	require.NoError(t, err)

	_, err = e.Process(newLimiterTestRequest(t))
	assert.ErrorIs(t, err, boom)
	assert.False(t, mr.Exists("tenant"))
}

func TestTPMColorMarker_NoRecordWithoutCollector(t *testing.T) {
	mr, client := newTPMTestRedis(t)
	e, err := NewTPMColorMarkerEngine(client, "tenant", []int{100}, "ns", &nextStubEngine{})
	require.NoError(t, err)

	resp, err := e.Process(newLimiterTestRequest(t))
	require.NoError(t, err)
	closeResponse(t, resp)
	assert.False(t, mr.Exists("tenant"))
}

func TestTPMColorMarker_RedisError(t *testing.T) {
	mr, client := newTPMTestRedis(t)
	next := &nextStubEngine{}
	e, err := NewTPMColorMarkerEngine(client, "tenant", []int{100}, "ns", next)
	require.NoError(t, err)
	mr.Close()

	_, err = e.Process(newLimiterTestRequest(t))
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrRateLimitReached)
	assert.Equal(t, 0, next.callCount)
}

// TestTPMColorMarker_RecordsReturnedAttemptOnly checks that only the usage of
// the response handed back is recorded, not that of a failed earlier attempt.
func TestTPMColorMarker_RecordsReturnedAttemptOnly(t *testing.T) {
	_, client := newTPMTestRedis(t)
	failed := usageEngine(1000, false)
	served := usageEngine(7, false)
	retry := octollm.EngineFunc(func(req *octollm.Request) (*octollm.Response, error) {
		resp, err := failed.Process(req)
		require.NoError(t, err)
		closeResponse(t, resp)
		return served.Process(req.WithContext(context.WithValue(req.Context(), contextKey("attempt"), 2)))
	})
	e, err := NewTPMColorMarkerEngine(client, "tenant", []int{100}, "ns", retry)
	require.NoError(t, err)

	resp, err := e.Process(newLimiterTestRequest(t))
	require.NoError(t, err)
	closeResponse(t, resp)
	assert.Equal(t, int64(7), mustReadTPM(t, client, "tenant"))
}

func estimateOf(tokens int64) TokenEstimateFunc {
	return func(*octollm.Request) (int64, error) { return tokens, nil }
}

func TestTPMColorMarker_ReservationSeenByConcurrentRequests(t *testing.T) {
	_, client := newTPMTestRedis(t)
	capture := &capturePriorityEngine{ns: "ns", next: usageEngine(10, false)}
	e, err := NewTPMColorMarkerEngine(client, "tenant", []int{100, 100}, "ns", capture)
	require.NoError(t, err)
	e.WithTokenEstimate(estimateOf(80))

	// No response is closed, so every request is still in flight when the next
	// one arrives: they see TPM 0, 80 and 160.
	var priorities []int
	for range 3 {
		_, err := e.Process(newLimiterTestRequest(t))
		require.NoError(t, err)
		priorities = append(priorities, capture.priority)
	}
	assert.Equal(t, []int{1, 1, 0}, priorities)
	assert.Equal(t, int64(240), mustReadTPM(t, client, "tenant"))

	_, err = e.Process(newLimiterTestRequest(t))
	assert.ErrorIs(t, err, ErrTPMRateLimitReached)
	assert.Equal(t, 3, capture.calls)
	assert.Equal(t, int64(240), mustReadTPM(t, client, "tenant"))
}

func TestTPMColorMarker_SettlesReservation(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name    string
		next    octollm.Engine
		wantErr error
		want    int64
	}{
		{"settled to usage", usageEngine(30, false), nil, 30},
		{"settled to stream usage", usageEngine(130, true), nil, 130},
		{"kept without usage", &nextStubEngine{}, nil, 80},
		{"refunded when next fails", &nextStubEngine{err: boom}, boom, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, client := newTPMTestRedis(t)
			e, err := NewTPMColorMarkerEngine(client, "tenant", []int{1000}, "ns", tt.next)
			require.NoError(t, err)
			e.WithTokenEstimate(estimateOf(80))

			resp, err := e.Process(newLimiterTestRequest(t))
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				assert.Equal(t, int64(80), mustReadTPM(t, client, "tenant"))
				closeResponse(t, resp)
			}
			assert.Equal(t, tt.want, mustReadTPM(t, client, "tenant"))
		})
	}
}

func TestTPMColorMarker_WindowGauge(t *testing.T) {
	// Bands [1000, 600, 300]: TPM below 1000 -> priority 2, below 1600 -> 1,
	// below 1900 -> 0, otherwise rejected.
	rates := []int{1000, 600, 300}
	tests := []struct {
		name     string
		window   int64
		estimate TokenEstimateFunc
		wantErr  bool
		want     recordedGauges
	}{
		{"admitted adds the reservation", 100, estimateOf(50), false, recordedGauges{"2": 150}},
		{"band is read before the reservation", 990, estimateOf(50), false, recordedGauges{"2": 1040}},
		{"second band", 1200, estimateOf(50), false, recordedGauges{"1": 1250}},
		{"rejected reports the window as read under exhausted", 1900, estimateOf(50), true, recordedGauges{TPMWindowPriorityExhausted: 1900}},
		{"no estimate reports the window as read", 100, nil, false, recordedGauges{"2": 100}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, client := newTPMTestRedis(t)
			mustRecordTPM(t, client, "tenant", tt.window)

			gauges := recordedGauges{}
			e, err := NewTPMColorMarkerEngine(client, "tenant", rates, "ns", usageEngine(10, false))
			require.NoError(t, err)
			e.WithTokenEstimate(tt.estimate).WithTPMWindowGauge(gauges)

			resp, err := e.Process(newLimiterTestRequest(t))
			if tt.wantErr {
				assert.ErrorIs(t, err, ErrTPMRateLimitReached)
			} else {
				require.NoError(t, err)
				closeResponse(t, resp)
			}
			// Settling on close does not write the gauge again.
			assert.Equal(t, tt.want, gauges)
		})
	}
}

func TestTPMColorMarker_WindowGaugeSkippedOnRedisError(t *testing.T) {
	mr, client := newTPMTestRedis(t)
	gauges := recordedGauges{}
	e, err := NewTPMColorMarkerEngine(client, "tenant", []int{100}, "ns", &nextStubEngine{})
	require.NoError(t, err)
	e.WithTPMWindowGauge(gauges)
	mr.Close()

	_, err = e.Process(newLimiterTestRequest(t))
	assert.Error(t, err)
	assert.Empty(t, gauges)
}

func TestTPMColorMarker_WindowGaugeSkippedWithoutRates(t *testing.T) {
	gauges := recordedGauges{}
	e, err := NewTPMColorMarkerEngine(nil, "k", nil, "ns", usageEngine(10, false))
	require.NoError(t, err)
	e.WithTPMWindowGauge(gauges)

	resp, err := e.Process(newLimiterTestRequest(t))
	require.NoError(t, err)
	closeResponse(t, resp)
	assert.Empty(t, gauges)
}

func TestTPMColorMarker_NoEstimateReservesNothing(t *testing.T) {
	estimates := map[string]TokenEstimateFunc{
		"error": func(*octollm.Request) (int64, error) {
			return 0, errors.New("non-text input")
		},
		"negative": estimateOf(-5),
	}
	for name, fn := range estimates {
		t.Run(name, func(t *testing.T) {
			mr, client := newTPMTestRedis(t)
			e, err := NewTPMColorMarkerEngine(client, "tenant", []int{1000}, "ns", usageEngine(30, false))
			require.NoError(t, err)
			e.WithTokenEstimate(fn)

			resp, err := e.Process(newLimiterTestRequest(t))
			require.NoError(t, err)
			assert.False(t, mr.Exists("tenant"))
			closeResponse(t, resp)
			assert.Equal(t, int64(30), mustReadTPM(t, client, "tenant"))
		})
	}
}
