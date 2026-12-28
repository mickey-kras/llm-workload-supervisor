package modelcheck

import (
	"context"
	"io"
	"os"
)

// Progress tells which file a check reads. Index counts from 1. Bytes is
// how much of all the files to read the check has read.
type Progress struct {
	File       string `json:"file"`
	Index      int    `json:"index"`
	Files      int    `json:"files"`
	Bytes      int64  `json:"bytes"`
	TotalBytes int64  `json:"totalBytes"`
}

// progressStep is how many bytes a check reads between two reports in one
// file.
const progressStep int64 = 256 << 20

// tracker counts the files and bytes of one run and reports them. It is
// used by one goroutine.
type tracker struct {
	report   func(Progress)
	current  Progress
	reported int64
}

type trackerKey struct{}

// withTracker gives ctx a tracker when report is not nil.
func withTracker(ctx context.Context, report func(Progress)) context.Context {
	if report == nil {
		return ctx
	}
	return context.WithValue(ctx, trackerKey{}, &tracker{report: report})
}

func trackerOf(ctx context.Context) *tracker {
	t, _ := ctx.Value(trackerKey{}).(*tracker)
	return t
}

// plan counts the files that the inventory reads, from their directory
// entries. A file that the inventory does not read adds nothing.
// compat holds the entries of the compatible tokenizer, which the inventory
// reads too.
func (t *tracker) plan(l layout, entries, compat []os.DirEntry) {
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || l.leftOut(name) || l.leavesOut(name) || (l.allowed(name) == "" && !bindableName(name)) {
			continue
		}
		t.count(entry)
	}
	for _, entry := range compat {
		t.count(entry)
	}
}

func (t *tracker) count(entry os.DirEntry) {
	t.current.Files++
	if info, err := entry.Info(); err == nil {
		t.current.TotalBytes += info.Size()
	}
}

// start reports the next file before it is read.
func (t *tracker) start(name string) {
	t.current.File = name
	t.current.Index++
	t.reported = t.current.Bytes
	t.report(t.current)
}

// read counts n bytes and reports at each progress step.
func (t *tracker) read(n int) {
	t.current.Bytes += int64(n)
	if t.current.Bytes-t.reported >= progressStep {
		t.reported = t.current.Bytes
		t.report(t.current)
	}
}

type countingReader struct {
	r io.Reader
	t *tracker
}

func (c countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.t.read(n)
	return n, err
}

// trackedReader counts what r reads when ctx has a tracker.
func trackedReader(ctx context.Context, r io.Reader) io.Reader {
	if t := trackerOf(ctx); t != nil {
		return countingReader{r: r, t: t}
	}
	return r
}
