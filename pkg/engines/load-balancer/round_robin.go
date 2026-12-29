package loadbalancer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"sync"
	"time"

	"github.com/infinigence/octollm/pkg/engines/limiter"
	"github.com/infinigence/octollm/pkg/errutils"
	"github.com/infinigence/octollm/pkg/octollm"
)

// ErrNoAvailableEndpoint is returned when no backend can be selected and
// there is no previous attempt error to return.
var ErrNoAvailableEndpoint = errors.New("no backend engine available")

type BackendItem struct {
	Name   string // optional
	Weight int
	Engine octollm.Engine
	// MaxConcurrencyFn returns this backend's maximum concurrency for the request.
	MaxConcurrencyFn func(req *octollm.Request) int
	// ConcurrencyKeyFn returns this backend's in-flight Redis ZSET key for the request.
	ConcurrencyKeyFn func(req *octollm.Request) string
	// Layer is the non-negative scheduling priority; a higher value is tried first. Affinity
	// candidates are tried before any layer; after them, backends in a lower layer are selected only
	// after every backend in the higher layers has been tried for the request. Weights apply within a
	// layer. Only ShardKeyWeightedRoundRobin uses it.
	Layer int
}

type wrrBackend struct {
	name          string
	weight        int
	engine        octollm.Engine
	currentWeight int
}

func (b *wrrBackend) String() string {
	return fmt.Sprintf("{%s w=%d cw=%d}", b.name, b.weight, b.currentWeight)
}

type WeightedRoundRobin struct {
	mu       sync.Mutex
	backends []*wrrBackend

	retryTimeout  time.Duration
	retryMaxCount int
}

var _ octollm.Engine = (*WeightedRoundRobin)(nil)

type loadBalancerMetadataKey string

const (
	// backendName stores the name of the backend selected by the load balancer.
	backendName loadBalancerMetadataKey = "backend_name"
)

// GetSelectedBackendName retrieves the selected backend name from request metadata.
func GetSelectedBackendName(req *octollm.Request) (string, bool) {
	val, ok := req.GetMetadataValue(backendName)
	if !ok {
		return "", false
	}
	name, ok := val.(string)
	return name, ok
}

func isRetriableError(err error) bool {
	if err == nil {
		return false
	}
	var upstreamErr *errutils.UpstreamRespError
	if errors.As(err, &upstreamErr) {
		if upstreamErr.StatusCode == http.StatusRequestEntityTooLarge ||
			upstreamErr.StatusCode == http.StatusBadRequest ||
			upstreamErr.StatusCode == http.StatusUnauthorized ||
			upstreamErr.StatusCode == http.StatusForbidden ||
			upstreamErr.StatusCode == http.StatusUnsupportedMediaType {
			return false
		}
	}
	return true
}

// isLimiterRejectError reports whether err is a local limiter reject rather
// than an error returned by the upstream.
func isLimiterRejectError(err error) bool {
	return errors.Is(err, limiter.ErrRateLimitReached)
}

// isBackendFailureError reports whether err is recorded as a backend failure.
// Client cancellation, limiter rejects, and request-inherent upstream 4xx
// (400/413/415) are not: the request itself is unacceptable, so another backend
// or a penalty on this one cannot help. Upstream 401/403 are, because they point
// at this backend's own credential, permission or quota. Upstream 429 is, also
// when mapped to a HandlerError: a backend rejecting requests fast holds few
// in-flight slots, so concurrency-based selection keeps preferring it unless
// admission limits it. Failover still uses isRetriableError.
func isBackendFailureError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if isLimiterRejectError(err) {
		return false
	}
	var upstreamErr *errutils.UpstreamRespError
	if errors.As(err, &upstreamErr) {
		if upstreamErr.StatusCode == http.StatusRequestEntityTooLarge ||
			upstreamErr.StatusCode == http.StatusBadRequest ||
			upstreamErr.StatusCode == http.StatusUnsupportedMediaType {
			return false
		}
	}
	return true
}

func NewWeightedRoundRobin(backends []BackendItem, retryTimeout time.Duration, retryMaxCount int) (*WeightedRoundRobin, error) {
	if len(backends) == 0 {
		return nil, fmt.Errorf("backends must have at least one item")
	}
	// if all weights are 0, set all weights to 1
	allZero := true
	for _, backend := range backends {
		if backend.Weight < 0 {
			return nil, fmt.Errorf("weight must be >= 0")
		}
		if backend.Weight != 0 {
			allZero = false
		}
	}
	wrrBackends := make([]*wrrBackend, len(backends))
	for i, backend := range backends {
		w := backend.Weight
		if allZero {
			w = 100
		}
		wrrBackends[i] = &wrrBackend{
			name:          backend.Name,
			weight:        w,
			engine:        backend.Engine,
			currentWeight: rand.Intn(w + 1),
		}
	}
	return &WeightedRoundRobin{
		backends:      wrrBackends,
		retryTimeout:  retryTimeout,
		retryMaxCount: retryMaxCount,
	}, nil
}

func (l *WeightedRoundRobin) Process(req *octollm.Request) (*octollm.Response, error) {
	// cache request body for retries
	if _, err := req.Body.Bytes(); err != nil {
		return nil, fmt.Errorf("failed to cache request body for retries: %w", err)
	}

	start := time.Now()
	retryCount := 0
	for {
		n, eng := l.GetNextEngine()
		slog.InfoContext(req.Context(), fmt.Sprintf("[WRR load balancer] will use engine name: %s", n))
		req.SetMetadataValue(backendName, n)
		resp, err := eng.Process(req)
		if err == nil {
			return resp, nil
		}
		if !isRetriableError(err) {
			slog.WarnContext(req.Context(), fmt.Sprintf("[WRR load balancer] error is not retriable, return without retry: %v", err))
			return resp, err
		}
		retryCount++
		if req.Context().Err() != nil {
			slog.WarnContext(req.Context(), fmt.Sprintf("[WRR load balancer] request context error: %v", req.Context().Err()))
			return resp, err
		}
		if time.Since(start) >= l.retryTimeout {
			slog.WarnContext(req.Context(), fmt.Sprintf("[WRR load balancer] retry peroid %v reached, return last resp and err", l.retryTimeout))
			return resp, err
		}
		if retryCount >= l.retryMaxCount {
			slog.WarnContext(req.Context(), fmt.Sprintf("[WRR load balancer] retry max count %d reached, return last resp and err", l.retryMaxCount))
			return resp, err
		}
		slog.InfoContext(req.Context(),
			fmt.Sprintf("[WRR load balancer] backend %s failed, will retry, count %d, time %v", n, retryCount, time.Since(start)),
			slog.String("backend_name", n),
		)
		modelName, _ := octollm.GetCtxValue[string](req, octollm.ContextKeyModelName)
		if !isLimiterRejectError(err) {
			totalFailoverRequestsCounter.WithLabelValues(modelName, n).Inc()
		}
	}
}

func (l *WeightedRoundRobin) GetNextEngine() (string, octollm.Engine) {
	l.mu.Lock()
	defer l.mu.Unlock()

	totalWeight := 0
	maxWeight := 0
	var maxWeightBackend *wrrBackend = nil
	for _, backend := range l.backends {
		backend.currentWeight += backend.weight
		totalWeight += backend.weight
		if backend.currentWeight > maxWeight {
			maxWeight = backend.currentWeight
			maxWeightBackend = backend
		}
	}
	if maxWeightBackend == nil {
		return "", nil
	}
	maxWeightBackend.currentWeight -= totalWeight
	return maxWeightBackend.name, maxWeightBackend.engine
}
