package main

import (
	"bytes"
	"io"
	"math/rand"
	"sync"
	"testing"
)

// countingReader counts the reads reaching the underlying file.
type countingReader struct {
	r     *bytes.Reader
	mu    sync.Mutex
	calls int
}

func (c *countingReader) ReadAt(b []byte, off int64) (int, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return c.r.ReadAt(b, off)
}

func TestCachedReaderAt(t *testing.T) {
	data := make([]byte, 3*cachePageSize+1234)
	rand.New(rand.NewSource(1)).Read(data)
	src := &countingReader{r: bytes.NewReader(data)}
	c := newCachedReaderAt(src, int64(len(data)))
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for i := 0; i < 2000; i++ {
				off := rng.Int63n(int64(len(data)))
				n := rng.Intn(3 * cachePageSize)
				buf := make([]byte, n)
				got, err := c.ReadAt(buf, off)
				want := len(data) - int(off)
				if want > n {
					want = n
				}
				if got != want || !bytes.Equal(buf[:got], data[off:int(off)+got]) {
					t.Errorf("ReadAt(%d, %d) = %d bytes, want %d", n, off, got, want)
					return
				}
				if got < n && err != io.EOF {
					t.Errorf("short read at %d without EOF: %v", off, err)
					return
				}
			}
		}(int64(g))
	}
	wg.Wait()
	if src.calls > 4 {
		t.Errorf("%d reads of the file, want one per page (4)", src.calls)
	}
	if _, err := c.ReadAt(make([]byte, 1), int64(len(data))); err != io.EOF {
		t.Errorf("read at the end: %v, want EOF", err)
	}
}
