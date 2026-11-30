package loadbalancer

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"sync/atomic"
	"time"

	"github.com/infinigence/octollm/pkg/engines/load-balancer/common"
	"github.com/redis/go-redis/v9"

	"github.com/infinigence/octollm/pkg/octollm"
)

type concurrencyBackend struct {
	name             string
	engine           octollm.Engine
	maxConcurrencyFn func(req *octollm.Request) int
	concurrencyKeyFn func(req *octollm.Request) string
}

type prioritizedBackend struct {
	backend        *concurrencyBackend
	strongCacheHit bool
}

func (pb *prioritizedBackend) isStrongCacheHit() bool {
	return pb.strongCacheHit
}

type RetryConfig struct {
	RetryTimeout  time.Duration // no default, must be set
	RetryMaxCount int           // defaults to len(backends)
	BackoffBase   time.Duration // defaults to retryTimeout+1, meaning backoff retry is disabled
	BackoffMax    time.Duration // defaults to backoffBase
	// MaxBackoffInflight caps how many requests of one LB instance may be in the backoff path at once;
	// beyond the cap a request skips backoff and returns its last error. 0 means no cap.
	// A request takes a slot on its first backoff and releases it when Process returns.
	MaxBackoffInflight int
}

// ShardKeyConcurrency implements a load balancer that:
//   - When affinityProvider is set: prioritizes backends resolved by the provider,
//     falling back to concurrency-based selection once all prioritized backends are exhausted.
//   - When affinityProvider is nil: selects the backend with the lowest
//     currentConcurrency/maxConcurrency ratio via Redis ZCard.
//   - Writes CacheHitKind onto each attempt request; Color Limiter enforces headroom.
type ShardKeyConcurrency struct {
	backends         []*concurrencyBackend
	affinityProvider AffinityProvider
	redisClient      *redis.Client
	rc               *RetryConfig
	backendAdmission BackendAdmission

	// backoffInflight counts requests holding a backoff slot, see RetryConfig.MaxBackoffInflight.
	backoffInflight atomic.Int64
}

var _ octollm.Engine = (*ShardKeyConcurrency)(nil)

// NewShardKeyConcurrency creates a load balancer that selects backends by backend affinity
// (when affinityProvider is non-nil) or by lowest concurrency ratio (when nil).
//
// Backends with Weight <= 0 are skipped unless MaxConcurrencyFn is set; a static Weight is wrapped
// as the request-time maximum concurrency when MaxConcurrencyFn is nil. A nil affinityProvider
// disables backend affinity. redisClient is required for selection. Each kept BackendItem must
// supply ConcurrencyKeyFn. A nil backendAdmission skips admission checks
// and preserves current balancer behavior.
func NewShardKeyConcurrency(
	backends []BackendItem,
	retryConf *RetryConfig,
	affinityProvider AffinityProvider,
	redisClient *redis.Client,
	backendAdmission BackendAdmission,
) (*ShardKeyConcurrency, error) {
	if redisClient == nil {
		return nil, fmt.Errorf("redisClient must be provided")
	}
	if retryConf == nil {
		return nil, fmt.Errorf("retryConf must be provided")
	}

	cb := make([]*concurrencyBackend, 0, len(backends))
	for _, b := range backends {
		if b.Weight <= 0 && b.MaxConcurrencyFn == nil {
			slog.Warn(fmt.Sprintf("[ShardKey Concurrency load balancer] backend %s has weight<=0 and no MaxConcurrencyFn, skipping", b.Name))
			continue
		}
		if b.ConcurrencyKeyFn == nil {
			return nil, fmt.Errorf("concurrencyKeyFn must be provided")
		}
		fn := b.MaxConcurrencyFn
		if fn == nil {
			w := b.Weight
			fn = func(*octollm.Request) int { return w }
		}
		cb = append(cb, &concurrencyBackend{
			name:             b.Name,
			engine:           b.Engine,
			maxConcurrencyFn: fn,
			concurrencyKeyFn: b.ConcurrencyKeyFn,
		})
	}
	if len(cb) == 0 {
		return nil, fmt.Errorf("backends must have at least one item")
	}

	rc := *retryConf
	if rc.RetryTimeout <= 0 {
		return nil, fmt.Errorf("retryConf.RetryTimeout must be > 0")
	}
	if rc.RetryMaxCount <= 0 {
		rc.RetryMaxCount = len(cb)
	}
	if rc.BackoffBase <= 0 {
		rc.BackoffBase = rc.RetryTimeout + time.Nanosecond
	}
	if rc.BackoffMax < rc.BackoffBase {
		rc.BackoffMax = rc.BackoffBase
	}

	return &ShardKeyConcurrency{
		backends:         cb,
		affinityProvider: affinityProvider,
		redisClient:      redisClient,
		rc:               &rc,
		backendAdmission: backendAdmission,
	}, nil
}

// tryEnterBackoff takes a backoff slot, failing when MaxBackoffInflight (> 0) slots are already taken.
func (l *ShardKeyConcurrency) tryEnterBackoff() bool {
	n := l.backoffInflight.Add(1)
	if limit := l.rc.MaxBackoffInflight; limit > 0 && n > int64(limit) {
		l.backoffInflight.Add(-1)
		return false
	}
	return true
}

func (l *ShardKeyConcurrency) resolveAffinity(req *octollm.Request) ([]*prioritizedBackend, AffinityCommitFunc, error) {
	if l.affinityProvider == nil {
		return nil, nil, nil
	}

	providerBackends, commit, err := l.affinityProvider.Resolve(req)
	if err != nil {
		return nil, nil, err
	}

	backendByName := make(map[string]*concurrencyBackend, len(l.backends))
	for _, b := range l.backends {
		if b.name != "" {
			backendByName[b.name] = b
		}
	}

	prioritized := make([]*prioritizedBackend, 0, len(providerBackends))
	for _, pb := range providerBackends {
		if pb == nil {
			continue
		}
		b, ok := backendByName[pb.Name]
		if !ok || b == nil {
			continue
		}
		prioritized = append(prioritized, &prioritizedBackend{
			backend:        b,
			strongCacheHit: pb.StrongCacheHit,
		})
	}
	return prioritized, commit, nil
}

// selectByConcurrency picks the backend with the lowest currentConcurrency/maxConcurrency ratio
// using Redis ZCard. Backends in excludeNames are skipped. Redis Exec failure falls back to a
// random positive-capacity backend.
func (l *ShardKeyConcurrency) selectByConcurrency(req *octollm.Request, excludeNames map[string]bool) *concurrencyBackend {
	ctx := req.Context()
	candidates := make([]*concurrencyBackend, 0, len(l.backends))
	for _, b := range l.backends {
		if b == nil || excludeNames[b.name] {
			continue
		}
		if b.concurrencyKeyFn == nil || b.concurrencyKeyFn(req) == "" {
			continue
		}
		candidates = append(candidates, b)
	}
	if len(candidates) == 0 {
		return nil
	}
	rand.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })

	pipe := l.redisClient.Pipeline()
	cmds := make([]*redis.IntCmd, len(candidates))
	for i, b := range candidates {
		cmds[i] = pipe.ZCard(ctx, b.concurrencyKeyFn(req))
	}
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		slog.WarnContext(ctx, fmt.Sprintf("[ShardKey Concurrency load balancer] failed to get concurrency counts from Redis: %v", err))
		usable := candidates[:0]
		for _, b := range candidates {
			if b.maxConcurrencyFn(req) > 0 {
				usable = append(usable, b)
			}
		}
		if len(usable) == 0 {
			return nil
		}
		return usable[0]
	}

	minRatio := math.MaxFloat64
	var selected *concurrencyBackend
	for i, b := range candidates {
		count, err := cmds[i].Result()
		if err != nil {
			continue
		}
		d := b.maxConcurrencyFn(req)
		if d <= 0 {
			continue
		}
		ratio := float64(count) / float64(d)
		if ratio < minRatio {
			minRatio = ratio
			selected = b
		}
	}
	return selected
}

func (l *ShardKeyConcurrency) Process(req *octollm.Request) (*octollm.Response, error) {
	// Materialize the request body once so every retry can read it again.
	if _, err := req.Body.Bytes(); err != nil {
		return nil, fmt.Errorf("failed to cache request body for retries: %w", err)
	}

	modelName, _ := octollm.GetCtxValue[string](req, octollm.ContextKeyModelName)

	prioritized, commitAffinity, err := l.resolveAffinity(req)
	if err != nil {
		return nil, err
	}

	prioritizedIndex := 0
	excludeNames := make(map[string]bool)

	start := time.Now()
	retryCount := 0
	backoffCount := 0
	inBackoff := false // whether this request holds a backoff slot
	expectKind := common.CacheMiss
	var lastRealResp *octollm.Response
	var lastRealErr error
	var lastN string
	var lastActualKind common.CacheHitKind
	for {
		var n string
		var eng octollm.Engine
		var actualKind common.CacheHitKind

		if prioritizedIndex < len(prioritized) {
			pb := prioritized[prioritizedIndex]
			prioritizedIndex++
			if pb == nil || pb.backend == nil {
				continue
			}
			b := pb.backend
			if excludeNames[b.name] {
				continue
			}
			strongCacheHit := pb.isStrongCacheHit()
			if strongCacheHit {
				expectKind = common.CacheHitStrong
			} else if expectKind != common.CacheHitStrong {
				expectKind = common.CacheHitWeak
			}
			n, eng = b.name, b.engine
			if strongCacheHit {
				actualKind = common.CacheHitStrong
			} else {
				actualKind = common.CacheHitWeak
			}
			slog.InfoContext(req.Context(),
				fmt.Sprintf("[ShardKey Concurrency load balancer] prioritized backend hit (strongCacheHit=%t): %s (index %d/%d)", strongCacheHit, n, prioritizedIndex, len(prioritized)),
				slog.String("backend_name", n),
			)
		} else {
			candidates := make([]string, 0, len(l.backends))
			for _, b := range l.backends {
				if b != nil && !excludeNames[b.name] {
					candidates = append(candidates, b.name)
				}
			}
			selected := l.selectByConcurrency(req, excludeNames)
			if selected == nil {
				// no candidate backend available, backoff and retry if within limits
				if backoffCount > 30 {
					backoffCount = 30 // cap backoff to avoid overflow
				}
				backoff := l.rc.BackoffBase * time.Duration(1<<backoffCount)
				if backoff > l.rc.BackoffMax {
					backoff = l.rc.BackoffMax
				} else {
					backoffCount++
				}
				backoff += time.Duration(rand.Int63n(int64(l.rc.BackoffBase)))
				if time.Since(start)+backoff < l.rc.RetryTimeout && (inBackoff || l.tryEnterBackoff()) {
					slog.WarnContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] no backend engine available, will backoff %v and retry (count %d)", backoff, retryCount))
					if !inBackoff {
						// hold the backoff slot until Process returns, however many times this request backs off
						inBackoff = true
						backoffWaitingRequestsGauge.WithLabelValues(modelName).Inc()
						defer func() {
							l.backoffInflight.Add(-1)
							backoffWaitingRequestsGauge.WithLabelValues(modelName).Dec()
						}()
					}
					select {
					case <-req.Context().Done():
						slog.WarnContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] request context error: %v", req.Context().Err()))
						return nil, fmt.Errorf("request context error during LB backoff: %w", req.Context().Err())
					case <-time.After(backoff):
						// re-calculate prioritized backends on retry, in case the affinity provider has changed.
						// and empty the excludeNames to allow all backends to be retried.
						prioritized, commitAffinity, err = l.resolveAffinity(req)
						if err != nil {
							return nil, err
						}
						prioritizedIndex = 0
						excludeNames = make(map[string]bool)
						continue
					}
				}

				// If we have a last real error, return it instead of "no backend engine available"
				// to avoid losing the original error context.
				if lastRealErr != nil {
					slog.WarnContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] no backend engine available on failover, returning previous error: %v", lastRealErr))
					cacheAwareRouteCounter.WithLabelValues(string(expectKind), string(lastActualKind), modelName, lastN).Inc()
					return lastRealResp, lastRealErr
				}
				return nil, fmt.Errorf("no backend engine available")
			}

			n, eng = selected.name, selected.engine
			actualKind = common.CacheMiss
			slog.InfoContext(req.Context(),
				fmt.Sprintf("[ShardKey Concurrency load balancer] no prioritized backend available (exhausted %d), fallback to concurrency-based selection: %s, candidates: %v", len(prioritized), n, candidates),
				slog.String("backend_name", n),
			)
		}

		var admissionDone AttemptDoneFunc
		if l.backendAdmission != nil {
			var allowed bool
			admissionDone, allowed = l.backendAdmission.BeforeAttempt(req, n)
			if !allowed {
				slog.InfoContext(req.Context(),
					fmt.Sprintf("[ShardKey Concurrency load balancer] skip backend denied by admission: %s", n),
					slog.String("backend_name", n),
				)
				excludeNames[n] = true
				continue
			}
		}

		attemptReq := req.WithContext(context.WithValue(req.Context(), common.ContextKeyCacheHitKind, actualKind))
		attemptReq.SetMetadataValue(backendName, n)
		resp, err := eng.Process(attemptReq)
		if admissionDone != nil {
			if err == nil {
				admissionDone(true)
			} else {
				if isBackendFailureError(err) {
					admissionDone(false)
				}
			}
		}
		if err == nil {
			if commitAffinity != nil {
				if commitErr := commitAffinity(n); commitErr != nil {
					slog.WarnContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] failed to commit shard key mapping: %v", commitErr))
				}
			}
			if retryCount > 0 {
				slog.InfoContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] succeeded after %d retries, total time %v", retryCount, time.Since(start)))
			}
			cacheAwareRouteCounter.WithLabelValues(string(expectKind), string(actualKind), modelName, n).Inc()
			return resp, nil
		}

		// The following logic handles the case where err is non-nil.
		if !isRetriableError(err) {
			slog.WarnContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] error is not retriable, return without retry: %v", err))
			cacheAwareRouteCounter.WithLabelValues(string(expectKind), string(actualKind), modelName, n).Inc()
			return resp, err
		}

		lastRealResp, lastRealErr = resp, err
		lastN, lastActualKind = n, actualKind
		retryCount++
		excludeNames[n] = true
		if req.Context().Err() != nil {
			slog.WarnContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] request context error: %v", req.Context().Err()))
			cacheAwareRouteCounter.WithLabelValues(string(expectKind), string(actualKind), modelName, n).Inc()
			return lastRealResp, lastRealErr
		}
		if time.Since(start) >= l.rc.RetryTimeout {
			slog.WarnContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] retry period %v reached, return last resp and err", l.rc.RetryTimeout))
			cacheAwareRouteCounter.WithLabelValues(string(expectKind), string(actualKind), modelName, n).Inc()
			return lastRealResp, lastRealErr
		}
		if retryCount >= l.rc.RetryMaxCount {
			slog.WarnContext(req.Context(), fmt.Sprintf("[ShardKey Concurrency load balancer] retry max count %d reached, return last resp and err", l.rc.RetryMaxCount))
			cacheAwareRouteCounter.WithLabelValues(string(expectKind), string(actualKind), modelName, n).Inc()
			return lastRealResp, lastRealErr
		}
		slog.InfoContext(req.Context(),
			fmt.Sprintf("[ShardKey Concurrency load balancer] backend %s failed, will retry, count %d, time %v", n, retryCount, time.Since(start)),
			slog.String("backend_name", n),
		)
		if !isLimiterRejectError(err) {
			totalFailoverRequestsCounter.WithLabelValues(modelName, n).Inc()
		}
	}
}
