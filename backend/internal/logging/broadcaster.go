package logging

import (
	"io"
	"os"
	"sync"
)

const defaultHistoryLimit = 100

// Broadcaster tees log writes to an underlying writer (stdout by default) and
// broadcasts lines to subscribed SSE clients while retaining recent history.
type Broadcaster struct {
	mu           sync.Mutex
	out          io.Writer
	clients      map[chan string]struct{}
	history      []string
	historyLimit int
}

// NewBroadcaster creates a Broadcaster that mirrors output to os.Stdout.
func NewBroadcaster() *Broadcaster {
	return NewBroadcasterWithWriter(os.Stdout, defaultHistoryLimit)
}

// NewBroadcasterWithWriter creates a Broadcaster writing to out with the given history capacity.
func NewBroadcasterWithWriter(out io.Writer, historyLimit int) *Broadcaster {
	if historyLimit <= 0 {
		historyLimit = defaultHistoryLimit
	}
	return &Broadcaster{
		out:          out,
		clients:      make(map[chan string]struct{}),
		history:      make([]string, 0, historyLimit),
		historyLimit: historyLimit,
	}
}

// Write implements io.Writer.
func (b *Broadcaster) Write(p []byte) (int, error) {
	if b.out != nil {
		_, _ = b.out.Write(p)
	}

	msg := string(p)

	b.mu.Lock()
	defer b.mu.Unlock()

	if len(b.history) >= b.historyLimit {
		b.history = b.history[1:]
	}
	b.history = append(b.history, msg)

	for ch := range b.clients {
		select {
		case ch <- msg:
		default:
		}
	}
	return len(p), nil
}

// Register subscribes ch to future log messages and replays buffered history without blocking.
func (b *Broadcaster) Register(ch chan string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.clients[ch] = struct{}{}
	for _, msg := range b.history {
		select {
		case ch <- msg:
		default:
			return
		}
	}
}

// Unregister removes ch from active subscribers and closes it.
func (b *Broadcaster) Unregister(ch chan string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.clients[ch]; ok {
		delete(b.clients, ch)
		close(ch)
	}
}
