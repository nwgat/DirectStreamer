package stream

import (
	"io"
	"sync"
	"time"
)

// ThrottledReader wraps an io.Reader with a token-bucket rate limiter.
type ThrottledReader struct {
	r           io.Reader
	bytesPerSec float64
	bucketSize  float64
	tokens      float64
	lastCheck   time.Time
	mu          sync.Mutex
}

// NewThrottledReader creates a ThrottledReader capped at bytesPerSec.
func NewThrottledReader(r io.Reader, bytesPerSec int) *ThrottledReader {
	bps := float64(bytesPerSec)
	return &ThrottledReader{
		r:           r,
		bytesPerSec: bps,
		bucketSize:  bps * 2,
		tokens:      bps,
		lastCheck:   time.Now(),
	}
}

// Read reads up to len(p) bytes from the underlying reader while respecting the rate limit.
func (tr *ThrottledReader) Read(p []byte) (int, error) {
	if tr.bytesPerSec <= 0 {
		return tr.r.Read(p)
	}

	for {
		tr.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(tr.lastCheck).Seconds()
		tr.lastCheck = now

		tr.tokens += elapsed * tr.bytesPerSec
		if tr.tokens > tr.bucketSize {
			tr.tokens = tr.bucketSize
		}

		needed := float64(len(p))
		if tr.tokens < needed {
			if tr.tokens < 1 {
				sleepTime := time.Duration((needed / tr.bytesPerSec) * float64(time.Second))
				tr.mu.Unlock()
				time.Sleep(sleepTime)
				continue
			}
			needed = tr.tokens
		}

		tr.tokens -= needed
		tr.mu.Unlock()
		return tr.r.Read(p[:int(needed)])
	}
}
