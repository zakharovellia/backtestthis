package quoteload

import "time"

// FastRetry shortens the retry pauses for a test and returns the restore
// function, so a retry test does not spend seconds waiting out the backoff the
// production policy needs.
func FastRetry(t interface{ Cleanup(func()) }) {
	base, max := retryBase, retryMax
	retryBase, retryMax = time.Millisecond, 2*time.Millisecond
	t.Cleanup(func() { retryBase, retryMax = base, max })
}
