//go:build linux

package steeringtest

import (
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// OpenCounter counts how often watched files and directories are opened, as
// the kernel reports it (inotify). It sees every open of a watched entry by
// any code of the process, so it does not depend on a seam: a read that
// bypassed steering.ContextGuides would still be counted. An lstat is not an
// open and is not counted.
type OpenCounter struct {
	fd     int
	paths  map[int32]string
	counts map[string]int
}

// WatchOpens starts counting opens of the given existing files and
// directories. For a directory, opening the directory itself and opening an
// entry directly inside it are both counted, the latter under its own path.
// It returns nil where the kernel offers no inotify.
func WatchOpens(t testing.TB, paths ...string) *OpenCounter {
	t.Helper()
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if err != nil {
		return nil
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	c := &OpenCounter{fd: fd, paths: map[int32]string{}, counts: map[string]int{}}
	for _, p := range paths {
		// The closes are watched too, although only opens are counted: the
		// kernel merges two identical events that follow each other unread, and
		// the close between two opens of the same file keeps them apart.
		wd, err := syscall.InotifyAddWatch(fd, p, syscall.IN_OPEN|syscall.IN_CLOSE_NOWRITE|syscall.IN_CLOSE_WRITE)
		if err != nil {
			t.Fatalf("watch %s: %v", p, err)
		}
		c.paths[int32(wd)] = p
	}
	return c
}

// Counts returns the opens seen so far, by path.
func (c *OpenCounter) Counts() map[string]int {
	buf := make([]byte, 64<<10)
	for {
		n, err := syscall.Read(c.fd, buf)
		if n <= 0 || err != nil {
			break
		}
		for off := 0; off+syscall.SizeofInotifyEvent <= n; {
			ev := (*syscall.InotifyEvent)(unsafe.Pointer(&buf[off]))
			name := ""
			if ev.Len > 0 {
				raw := buf[off+syscall.SizeofInotifyEvent : off+syscall.SizeofInotifyEvent+int(ev.Len)]
				for i, b := range raw {
					if b == 0 {
						raw = raw[:i]
						break
					}
				}
				name = string(raw)
			}
			if ev.Mask&syscall.IN_OPEN != 0 {
				p := c.paths[ev.Wd]
				if name != "" {
					p = filepath.Join(p, name)
				}
				c.counts[p]++
			}
			off += syscall.SizeofInotifyEvent + int(ev.Len)
		}
	}
	out := make(map[string]int, len(c.counts))
	for k, v := range c.counts {
		out[k] = v
	}
	return out
}
