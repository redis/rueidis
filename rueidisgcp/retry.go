package rueidisgcp

import (
	"math/rand/v2"
	"strings"
	"time"

	"github.com/redis/rueidis"
)

// Backoff settings: full jitter over retryBase·2^attempt, capped at retryCap. After
// maxRetryAttempts attempts, memorystoreRetryDelay stops retrying.
const (
	retryBase        = 50 * time.Millisecond
	retryCap         = 2 * time.Second
	maxRetryAttempts = 20

	// Memorystore IAM backend errors, which Google says to retry with exponential backoff:
	// iamBackoff is full jitter over iamBackoffBase·2^attempt, capped at iamBackoffCap. After
	// maxIAMOtherAttempts handshakes answered with ERR_IAM_OTHER, connectWithRetries stops
	// retrying for a username other than "default": Memorystore also sends that error for an
	// invalid username, which no retry fixes.
	iamBackoffBase      = 250 * time.Millisecond
	iamBackoffCap       = 10 * time.Second
	maxIAMOtherAttempts = 3
)

// memorystoreRetryDelay is exponential backoff with full jitter, so clients that lose their
// connections together don't retry together. It is a rueidis.RetryDelayFn: negative stops
// retrying, 0 retries now, positive waits.
//
// rueidis calls it only for errors it retries: network errors, LOADING, and in cluster
// mode TRYAGAIN and CLUSTERDOWN. An error reply to a connection's HELLO, such as
// Memorystore's ERR_IAM_*, is not one of them: rueidis returns that error instead.
// For ERR_IAM_* replies, connectWithRetries and the dial gate back off themselves, with
// iamBackoff.
func memorystoreRetryDelay(attempts int, _ rueidis.Completed, _ error) time.Duration {
	if attempts >= maxRetryAttempts {
		return -1
	}
	return fullJitter(retryBase, retryCap, attempts)
}

// isIAMBackendError reports Memorystore's IAM backend replies, which Google says to retry
// with exponential backoff: ERR_IAM_EXHAUSTED (quota) and ERR_IAM_OTHER (transient, or an
// invalid username).
func isIAMBackendError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "ERR_IAM_EXHAUSTED") || strings.Contains(msg, "ERR_IAM_OTHER")
}

// isIAMOtherError reports Memorystore's ERR_IAM_OTHER reply: a transient IAM backend error,
// or an invalid username. Google says to retry it only when the username is valid.
func isIAMOtherError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "ERR_IAM_OTHER")
}

// iamBackoff is the wait after the attempt-th consecutive IAM backend error: full jitter
// over 250ms·2^attempt, capped at 10s.
func iamBackoff(attempt int) time.Duration {
	return fullJitter(iamBackoffBase, iamBackoffCap, attempt)
}

// fullJitter returns a random duration in (0, min(base·2^attempt, limit)].
func fullJitter(base, limit time.Duration, attempt int) time.Duration {
	backoff := base << min(max(attempt, 0), 16)
	if backoff <= 0 || backoff > limit {
		backoff = limit
	}
	return time.Duration(rand.Int64N(int64(backoff)) + 1)
}
