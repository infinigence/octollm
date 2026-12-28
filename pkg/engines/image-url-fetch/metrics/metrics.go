// Package metrics exposes Prometheus instruments for the image URL fetch engine.
// Units: bytes for sizes; HTTP fetch wall time in milliseconds (typical for download latency dashboards).
// Callers may wrap the Registerer (namespace, labels, buckets) before passing it to New.
//
// Every metric carries a pair_id label. The engine does not know where a pair ID comes from:
// the host supplies an ImageURLFetchConfig.PairIDFunc (mirroring how limiter engines take host-owned
// label dimensions) and the engine binds it per request with M.WithPairID. When no pair ID is
// available the label value is empty, matching media_download_engine's convention.
//
// Metric layering (important for dashboards):
//   - Counters/histograms updated from ImageURLFetchEngine.fetchRemoteImageOnce describe the engine path only:
//     IncHTTPFetches and ObserveDecodedBytes run only when the engine loads the image body itself (store Get miss,
//     then HTTPClient.Do to the remote URL). They do not run on store Get hits, so decoded_bytes is not double-counted
//     when serving from cache.
//   - IncCacheHits counts successful Store.Get from the engine’s perspective (including IndexHTTPStore index hits).
//     IndexHTTPStore may still perform HTTP GET inside Get for telemetry/refetch; that is not counted on
//     image_url_fetch_http_fetches_total. Use IndexHTTPStore’s own metrics (duration/decoded bytes there) if you need
//     origin HTTP volume for that mode.
//   - ObserveHTTPFetchDuration records per-URL cold HTTP GET wall time (store miss path only).
//   - ObserveRequestFetchDuration records request-level wall time from starting concurrent fetches
//     until all complete (matches Process fetch_duration log; includes cache hits and HTTP).
//   - IncRejectedDueToImageDownload is incremented when Process returns an error after at least one
//     remote image URL failed to load (HTTP error, timeout, per-URL cap, read error, etc.).
package metrics

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type pairIDCtxKey struct{}

// ContextWithPairID attaches pairID to ctx so Store implementations (e.g. IndexHTTPStore) can
// label their own metrics with the same pair_id as the engine request that triggered them.
func ContextWithPairID(ctx context.Context, pairID string) context.Context {
	if pairID == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, pairIDCtxKey{}, pairID)
}

// PairIDFromContext returns the pair ID attached by ContextWithPairID, or "".
func PairIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if pairID, ok := ctx.Value(pairIDCtxKey{}).(string); ok {
		return pairID
	}
	return ""
}

// M holds histograms and counters registered with the provided Registerer.
// A zero M or one built with New(nil) is a no-op safe to call from the engine.
// Use WithPairID to obtain a shallow copy bound to a pair_id label value; the bound copy
// shares all collectors with the original, so both record into the same metric families.
// See package comment for how http_fetches vs cache_hits vs decoded_bytes relate.
type M struct {
	disabled bool
	pairID   string

	decodedBytes              *prometheus.HistogramVec
	requestSumBytes           *prometheus.HistogramVec
	httpFetchMilliseconds     *prometheus.HistogramVec
	requestFetchMilliseconds  *prometheus.HistogramVec
	requestCacheHitRatio      *prometheus.HistogramVec
	httpFetchesTotal          *prometheus.CounterVec
	cacheHitsTotal            *prometheus.CounterVec
	fullCacheHitRequestsTotal *prometheus.CounterVec
	// Requests that stop at this engine because a remote image could not be fetched (not size-sum policy after success).
	rejectedDueToImageDownload *prometheus.CounterVec
}

var pairIDLabels = []string{"pair_id"}

// New registers metrics on reg. If reg is nil, returns a no-op *M and nil error.
// If any collector fails to register, returns that error.
func New(reg prometheus.Registerer) (*M, error) {
	if reg == nil {
		return &M{disabled: true}, nil
	}

	decodedBytes := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "image_url_fetch_decoded_bytes",
		Help: "Decoded image payload size in bytes (raw image, not base64 length) per engine cold load only. " +
			"Omitted when Store.Get hits so the same logical image is not counted again in this histogram.",
		Buckets: prometheus.ExponentialBuckets(1024, 2, 20), // 1KiB .. ~1GiB
	}, pairIDLabels)
	requestSum := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "image_url_fetch_request_decoded_bytes_sum",
		Help:    "Sum of decoded image bytes for unique remote URLs in one engine request (after all fetches succeed).",
		Buckets: prometheus.ExponentialBuckets(4096, 2, 22),
	}, pairIDLabels)
	httpMs := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "image_url_fetch_http_fetch_duration_milliseconds",
		Help: "Wall time in milliseconds for one successful HTTP GET and body read in the engine (store miss path only).",
		// Same shape as DefBuckets (0.005s..10s) expressed in ms.
		Buckets: []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000},
	}, pairIDLabels)
	requestFetchMs := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "image_url_fetch_request_fetch_duration_milliseconds",
		Help: "Wall time in milliseconds to complete all remote image fetches in one request " +
			"(concurrent; includes cache hits and HTTP misses).",
		Buckets: []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000},
	}, pairIDLabels)
	requestCacheHitRatio := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "image_url_fetch_request_cache_hit_ratio",
		Help:    "Fraction of remote, non-data image URLs served from cache in one request; 0 means no image hit and 1 means every remote image hit.",
		Buckets: []float64{0, 0.25, 0.5, 0.75, 0.99, 1},
	}, pairIDLabels)
	httpFetches := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "image_url_fetch_http_fetches_total",
		Help: "Successful remote HTTP GETs issued by the engine after a store miss (not counting HTTP inside IndexHTTPStore.Get).",
	}, pairIDLabels)
	cacheHits := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "image_url_fetch_cache_hits_total",
		Help: "Successful Store.Get from the engine (disk hit, or IndexHTTPStore index hit; latter may still refetch via HTTP inside the store).",
	}, pairIDLabels)
	fullCacheHitRequests := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "image_url_fetch_full_cache_hit_requests_total",
		Help: "Remote-image requests whose every remote image was served from cache and passed request image-size validation.",
	}, pairIDLabels)
	rejectedDownload := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "image_url_fetch_download_failed_rejects_total",
		Help: "Requests not forwarded to the next engine because loading at least one remote image failed " +
			"(non-2xx HTTP, timeout, body read error, per-URL byte cap during fetch, etc.).",
	}, pairIDLabels)

	for _, c := range []prometheus.Collector{
		decodedBytes, requestSum, httpMs, requestFetchMs, requestCacheHitRatio, httpFetches, cacheHits, fullCacheHitRequests, rejectedDownload,
	} {
		if err := reg.Register(c); err != nil {
			return nil, err
		}
	}

	return &M{
		decodedBytes:               decodedBytes,
		requestSumBytes:            requestSum,
		httpFetchMilliseconds:      httpMs,
		requestFetchMilliseconds:   requestFetchMs,
		requestCacheHitRatio:       requestCacheHitRatio,
		httpFetchesTotal:           httpFetches,
		cacheHitsTotal:             cacheHits,
		fullCacheHitRequestsTotal:  fullCacheHitRequests,
		rejectedDueToImageDownload: rejectedDownload,
	}, nil
}

// WithPairID returns a shallow copy of m bound to pairID. The copy shares all collectors
// with m and is safe for concurrent use. Nil and disabled receivers are returned unchanged.
func (m *M) WithPairID(pairID string) *M {
	if m == nil || m.disabled {
		return m
	}
	cp := *m
	cp.pairID = pairID
	return &cp
}

// ObserveDecodedBytes records payload size for one engine cold load (store miss then HTTP). Cache hits skip this.
func (m *M) ObserveDecodedBytes(n int64) {
	if m == nil || m.disabled {
		return
	}
	m.decodedBytes.WithLabelValues(m.pairID).Observe(float64(n))
}

// ObserveRequestSumBytes records the sum of decoded bytes for unique URLs in one request.
func (m *M) ObserveRequestSumBytes(sum int64) {
	if m == nil || m.disabled {
		return
	}
	m.requestSumBytes.WithLabelValues(m.pairID).Observe(float64(sum))
}

// ObserveHTTPFetchDuration records duration for the engine’s successful HTTP GET + body read (cold path).
func (m *M) ObserveHTTPFetchDuration(d time.Duration) {
	if m == nil || m.disabled {
		return
	}
	m.httpFetchMilliseconds.WithLabelValues(m.pairID).Observe(d.Seconds() * 1000)
}

// ObserveRequestFetchDuration records wall time to finish all concurrent remote image fetches in one request.
func (m *M) ObserveRequestFetchDuration(d time.Duration) {
	if m == nil || m.disabled {
		return
	}
	m.requestFetchMilliseconds.WithLabelValues(m.pairID).Observe(d.Seconds() * 1000)
}

// ObserveRequestCacheHitRatio records the cache-hit fraction across remote, non-data images in one request.
func (m *M) ObserveRequestCacheHitRatio(ratio float64) {
	if m == nil || m.disabled {
		return
	}
	m.requestCacheHitRatio.WithLabelValues(m.pairID).Observe(ratio)
}

// IncHTTPFetches increments successful remote fetches performed by the engine HTTPClient (cold path after store miss).
func (m *M) IncHTTPFetches() {
	if m == nil || m.disabled {
		return
	}
	m.httpFetchesTotal.WithLabelValues(m.pairID).Inc()
}

// IncCacheHits increments when the engine’s Store.Get returns ok (disk or index hit; not an all-network counter).
func (m *M) IncCacheHits() {
	if m == nil || m.disabled {
		return
	}
	m.cacheHitsTotal.WithLabelValues(m.pairID).Inc()
}

// IncFullCacheHitRequests increments once when every remote image in the request was served from cache.
func (m *M) IncFullCacheHitRequests() {
	if m == nil || m.disabled {
		return
	}
	m.fullCacheHitRequestsTotal.WithLabelValues(m.pairID).Inc()
}

// IncRejectedDueToImageDownload records one request that failed before Next because a remote image could not be fetched.
func (m *M) IncRejectedDueToImageDownload() {
	if m == nil || m.disabled {
		return
	}
	m.rejectedDueToImageDownload.WithLabelValues(m.pairID).Inc()
}
