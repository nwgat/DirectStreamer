package logging

import (
	"bytes"
	"testing"
)

func TestBroadcasterHistoryAndReplay(t *testing.T) {
	var sink bytes.Buffer
	b := NewBroadcasterWithWriter(&sink, 2)

	_, _ = b.Write([]byte("line1\n"))
	_, _ = b.Write([]byte("line2\n"))
	_, _ = b.Write([]byte("line3\n"))

	ch := make(chan string, 4)
	b.Register(ch)
	defer b.Unregister(ch)

	if got := <-ch; got != "line2\n" {
		t.Fatalf("expected line2, got %q", got)
	}
	if got := <-ch; got != "line3\n" {
		t.Fatalf("expected line3, got %q", got)
	}

	_, _ = b.Write([]byte("line4\n"))
	if got := <-ch; got != "line4\n" {
		t.Fatalf("expected line4, got %q", got)
	}
}
