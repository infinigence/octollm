package image_url_fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/infinigence/octollm/pkg/octollm"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type errorReadCloser struct{ err error }

func (r errorReadCloser) Read([]byte) (int, error) { return 0, r.err }
func (r errorReadCloser) Close() error             { return nil }

func newErrorClassifyEngine(t *testing.T, rt http.RoundTripper, timeout time.Duration) *ImageURLFetchEngine {
	t.Helper()
	next := octollm.EngineFunc(func(*octollm.Request) (*octollm.Response, error) {
		return octollm.NewNonStreamResponse(http.StatusOK, nil, octollm.NewBodyFromBytes([]byte(`{}`), nil)), nil
	})
	eng, err := NewImageURLFetchEngine(ImageURLFetchConfig{
		Next:       next,
		HTTPClient: &http.Client{Transport: rt},
		Timeout:    timeout,
	})
	require.NoError(t, err)
	return eng
}

func imageErrorClassifyRequest(t *testing.T, rawURL string) *octollm.Request {
	t.Helper()
	raw := []byte(fmt.Sprintf(`{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":%q}}]}]}`, rawURL))
	req := octollm.NewRequest(httptest.NewRequest(http.MethodPost, "/", nil), octollm.APIFormatChatCompletions)
	req.Body = octollm.NewBodyFromBytes(raw, testChatBodyParser)
	return req
}

func TestImageURLFetchEngine_upstreamStatusError(t *testing.T) {
	t.Parallel()
	const rawURL = "https://example.com/x.png"
	for _, status := range []int{
		http.StatusRequestEntityTooLarge,
		http.StatusUnsupportedMediaType,
		http.StatusUnprocessableEntity,
		http.StatusNotFound,
		http.StatusInternalServerError,
	} {
		t.Run(fmt.Sprintf("status-%d", status), func(t *testing.T) {
			t.Parallel()
			rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode:    status,
					Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
					Header:        http.Header{"Content-Type": []string{"image/png"}},
					Body:          io.NopCloser(strings.NewReader("")),
					ContentLength: 0,
				}, nil
			})
			eng := newErrorClassifyEngine(t, rt, 0)

			_, err := eng.Process(imageErrorClassifyRequest(t, rawURL))
			require.Error(t, err)
			require.ErrorIs(t, err, ErrImageDownload)
			require.ErrorIs(t, err, ErrImageURLFetch)
			require.NotErrorIs(t, err, ErrImageInvalidURL)

			var statusErr *UpstreamStatusError
			require.ErrorAs(t, err, &statusErr)
			require.Equal(t, status, statusErr.Status)
			require.Equal(t, rawURL, statusErr.URL)
			require.Contains(t, statusErr.Error(), fmt.Sprintf("HTTP %d", status))
		})
	}
}

func TestImageURLFetchEngine_transportError(t *testing.T) {
	t.Parallel()
	const rawURL = "https://example.com/x.png"
	dialErr := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, dialErr })
	eng := newErrorClassifyEngine(t, rt, 0)

	_, err := eng.Process(imageErrorClassifyRequest(t, rawURL))
	require.Error(t, err)
	require.ErrorIs(t, err, ErrImageDownload)
	require.ErrorIs(t, err, ErrImageURLFetch)
	require.ErrorIs(t, err, syscall.ECONNREFUSED)
	require.NotErrorIs(t, err, ErrImageInvalidURL)

	var statusErr *UpstreamStatusError
	require.False(t, errors.As(err, &statusErr))
}

func TestImageURLFetchEngine_transportTimeoutError(t *testing.T) {
	t.Parallel()
	const rawURL = "https://example.com/slow.png"
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	eng := newErrorClassifyEngine(t, rt, 20*time.Millisecond)

	_, err := eng.Process(imageErrorClassifyRequest(t, rawURL))
	require.Error(t, err)
	require.ErrorIs(t, err, ErrImageDownload)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	require.True(t, netErr.Timeout())
}

func TestImageURLFetchEngine_responseReadError(t *testing.T) {
	t.Parallel()
	const rawURL = "https://example.com/x.png"
	readErr := errors.New("connection reset by peer")
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": []string{"image/png"}},
			Body:          errorReadCloser{err: readErr},
			ContentLength: -1,
		}, nil
	})
	eng := newErrorClassifyEngine(t, rt, 0)

	_, err := eng.Process(imageErrorClassifyRequest(t, rawURL))
	require.Error(t, err)
	require.ErrorIs(t, err, ErrImageResponseRead)
	require.ErrorIs(t, err, ErrImageURLFetch)
	require.ErrorIs(t, err, readErr)
	require.NotErrorIs(t, err, ErrImageInvalidURL)
}

func TestImageURLFetchEngine_invalidURLError(t *testing.T) {
	t.Parallel()
	for _, rawURL := range []string{
		"ftp://example.com/x.png",
		"not-a-url",
		"http://[::1/x.png",
		"http:///x.png",
	} {
		t.Run(rawURL, func(t *testing.T) {
			t.Parallel()
			rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("transport must not be called for an invalid image URL")
				return nil, nil
			})
			eng := newErrorClassifyEngine(t, rt, 0)

			_, err := eng.Process(imageErrorClassifyRequest(t, rawURL))
			require.Error(t, err)
			require.ErrorIs(t, err, ErrImageInvalidURL)
			require.ErrorIs(t, err, ErrImageDownload)
			require.ErrorIs(t, err, ErrImageURLFetch)
			require.NotErrorIs(t, err, ErrImageResponseRead)
		})
	}
}
