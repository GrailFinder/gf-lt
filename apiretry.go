package main

import (
	"context"
	"gf-lt/config"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// nonRetryableAPIErrorRe matches quota, billing and subscription-limit errors.
// Providers often send these as HTTP 429, but retrying cannot clear them; pi
// has the same fail-fast classification.
var nonRetryableAPIErrorRe = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`GoUsageLimitError`,
	`FreeUsageLimitError`,
	`Monthly usage limit reached`,
	`available balance`,
	`insufficient_quota`,
	`out of budget`,
	`quota exceeded`,
	`billing`,
	`subscription_sharing_usage_limit_exceeded`,
	`subscription_sharing_workplace_individual_usage_limit_exceeded`,
	`"code"\s*:\s*"?1308`,
}, "|"))

// isRetryableAPIStatus reports whether an HTTP status is a transient failure
// worth retrying. Mirrors pi's provider retry policy (408, 409, 429, 5xx).
func isRetryableAPIStatus(status int) bool {
	return status == http.StatusRequestTimeout ||
		status == http.StatusConflict ||
		status == http.StatusTooManyRequests ||
		status >= 500
}

// shouldRetryAPIResponse classifies an HTTP error response. Retry transient
// statuses unless the body says the failure is a quota/billing limit.
func shouldRetryAPIResponse(status int, detailedError string) bool {
	if !isRetryableAPIStatus(status) {
		return false
	}
	if nonRetryableAPIErrorRe.MatchString(detailedError) {
		return false
	}
	return true
}

// serverRetryDelay parses Retry-After-Ms or Retry-After from response headers.
func serverRetryDelay(h http.Header) (time.Duration, bool) {
	if h == nil {
		return 0, false
	}
	if v := strings.TrimSpace(h.Get("retry-after-ms")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return time.Duration(f * float64(time.Millisecond)), true
		}
	}
	if v := strings.TrimSpace(h.Get("retry-after")); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return time.Duration(f * float64(time.Second)), true
		}
		if t, err := http.ParseTime(v); err == nil {
			return time.Until(t), true
		}
	}
	return 0, false
}

// apiRetryDelay returns the wait before retry attempt (1-based). Server
// Retry-After wins over the exponential backoff, both capped by
// APIRetryMaxDelay when that is non-zero.
func apiRetryDelay(cfg *config.Config, attempt int, h http.Header) time.Duration {
	delay := cfg.APIRetryDelay(attempt)
	if d, ok := serverRetryDelay(h); ok {
		delay = d
	}
	if delay < 0 {
		delay = 0
	}
	if max := cfg.APIRetryMaxDelay(); max > 0 && delay > max {
		delay = max
	}
	return delay
}

// sleepRetry waits for d, returning false if ctx is cancelled first. This is
// how F6/barge-in/shutdown abort a retry backoff without leaving a timer behind.
func sleepRetry(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return false
		default:
			return true
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
