package crash

import (
	"bytes"
	"fmt"
)

// Log keeps the start and the end of a log in bounded memory: the start has
// the versions and mods, the end has the crash. The zero value keeps nothing;
// set the limits first. It is not safe for concurrent use.
type Log struct {
	Head, Tail int // bytes
	head, tail []byte
	full       bool // head takes no more
	dropped    int
}

// Add appends a line.
func (l *Log) Add(line string) {
	n := len(line) + 1
	if !l.full && len(l.head)+n <= l.Head {
		l.head = append(append(l.head, line...), '\n')
		return
	}
	l.full = true
	l.tail = append(append(l.tail, line...), '\n')
	// Trim rarely: at most twice the limit is held.
	if len(l.tail) > 2*l.Tail {
		l.trim()
	}
}

func (l *Log) trim() {
	cut := len(l.tail) - l.Tail
	if cut <= 0 {
		return
	}
	// Whole lines only: half a line could hide half a secret.
	if i := bytes.IndexByte(l.tail[cut-1:], '\n'); i >= 0 {
		cut += i
	} else {
		cut = len(l.tail)
	}
	l.dropped += cut
	l.tail = append(make([]byte, 0, 2*l.Tail), l.tail[cut:]...)
}

func (l *Log) String() string {
	l.trim()
	if l.dropped == 0 {
		return string(l.head) + string(l.tail)
	}
	return string(l.head) + omitted(l.dropped) + string(l.tail)
}

func omitted(n int) string { return fmt.Sprintf("\n…… 中间省略 %d 字节 ……\n\n", n) }

// Shorten is Log for a file of size bytes of which head and tail were read.
// It drops the partial lines at the cut.
func Shorten(head, tail []byte, size int64) string {
	head = head[:bytes.LastIndexByte(head, '\n')+1]
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	} else {
		tail = nil
	}
	return string(head) + omitted(int(size)-len(head)-len(tail)) + string(tail)
}
