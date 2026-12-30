package image_url_fetch

import (
	"errors"
	"fmt"
)

var ErrImageURLFetch = errors.New("image url fetch engine")

// ImageURLFetchEngine errors are grouped into four categories. Each category
// wraps ErrImageURLFetch, so callers can first identify errors from this engine
// and then inspect only the category they need.
var (
	ErrImageRequestBody  = fmt.Errorf("%w: request body error", ErrImageURLFetch)
	ErrImageDownload     = fmt.Errorf("%w: image download error", ErrImageURLFetch)
	ErrImageResponseRead = fmt.Errorf("%w: image response read error", ErrImageURLFetch)
	ErrImageInternal     = fmt.Errorf("%w: internal error", ErrImageURLFetch)
)

// UpstreamStatusError reports a non-200 HTTP response from the image origin.
// It unwraps to ErrImageDownload so callers that only care about download
// failures keep matching with errors.Is.
type UpstreamStatusError struct {
	URL    string
	Status int
}

func (e *UpstreamStatusError) Error() string {
	return fmt.Sprintf("GET %q: HTTP %d", e.URL, e.Status)
}

func (e *UpstreamStatusError) Unwrap() error { return ErrImageDownload }

// ErrImageInvalidURL marks an image URL that cannot be requested at all:
// malformed, missing host, or a scheme other than http/https. It unwraps to
// ErrImageDownload.
var ErrImageInvalidURL = fmt.Errorf("%w: invalid image url", ErrImageDownload)
