package main

// cachedReaderAt keeps recently read pages of the squashfs image in memory.
//
// Both squashfs libraries read the archive with small ReadAt calls (a few
// hundred bytes of an inode or directory block at a time) and every open,
// stat or directory lookup walks several metadata blocks. On a local disk the
// OS file cache makes that cheap, but an image on a network share (SMB) pays a
// round trip per call: about 6-7 ms per file open, so a game opening tens of
// thousands of small files took minutes to start. The image is immutable, so
// its pages can be cached for the life of the mount.

import (
	"container/list"
	"io"
	"sync"
)

const (
	cachePageSize = 64 << 10  // bytes per cached page
	cacheMaxBytes = 256 << 20 // pages kept (least recently used dropped)
)

type cachePage struct {
	index int64
	data  []byte        // the page's bytes (shorter at the end of the file)
	err   error         // the read's error, other than io.EOF
	ready chan struct{} // closed once data/err are set
	elem  *list.Element // its place in the LRU list
}

type cachedReaderAt struct {
	r    io.ReaderAt
	size int64

	mu    sync.Mutex
	pages map[int64]*cachePage
	lru   *list.List // front: most recently used
	max   int
}

func newCachedReaderAt(r io.ReaderAt, size int64) *cachedReaderAt {
	return &cachedReaderAt{
		r:     r,
		size:  size,
		pages: make(map[int64]*cachePage),
		lru:   list.New(),
		max:   cacheMaxBytes / cachePageSize,
	}
}

// page returns page `index`, read once: concurrent callers wait for the
// first one's read; other pages are read in parallel.
func (c *cachedReaderAt) page(index int64) *cachePage {
	c.mu.Lock()
	if p, ok := c.pages[index]; ok {
		c.lru.MoveToFront(p.elem)
		c.mu.Unlock()
		<-p.ready
		return p
	}
	p := &cachePage{index: index, ready: make(chan struct{})}
	p.elem = c.lru.PushFront(p)
	c.pages[index] = p
	for c.lru.Len() > c.max {
		old := c.lru.Back().Value.(*cachePage)
		c.lru.Remove(old.elem)
		delete(c.pages, old.index)
	}
	c.mu.Unlock()

	off := index * cachePageSize
	n := int64(cachePageSize)
	if off+n > c.size {
		n = c.size - off
	}
	buf := make([]byte, n)
	got, err := c.r.ReadAt(buf, off)
	if err == io.EOF && int64(got) == n {
		err = nil
	}
	p.data = buf[:got]
	p.err = err
	close(p.ready)
	if err != nil {
		// not kept: a failed read is retried by the next caller
		c.mu.Lock()
		if c.pages[index] == p {
			c.lru.Remove(p.elem)
			delete(c.pages, index)
		}
		c.mu.Unlock()
	}
	return p
}

func (c *cachedReaderAt) ReadAt(b []byte, off int64) (int, error) {
	if off < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	done := 0
	for done < len(b) {
		pos := off + int64(done)
		if pos >= c.size {
			return done, io.EOF
		}
		p := c.page(pos / cachePageSize)
		in := int(pos % cachePageSize)
		if in >= len(p.data) {
			if p.err != nil {
				return done, p.err
			}
			return done, io.EOF
		}
		done += copy(b[done:], p.data[in:])
	}
	return done, nil
}
