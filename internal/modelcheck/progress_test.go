package modelcheck

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// The check reports each file it reads, in name order, before reading it.
func TestRunReportsEachFileItReads(t *testing.T) {
	files := modelFiles()
	files["README.md"] = "notes"
	files["training_report.txt"] = "left out"
	root := writeModel(t, files)
	var seen []Progress
	c := testChecker()
	c.Progress = func(p Progress) { seen = append(seen, p) }
	run(t, c, root)
	names := []string{}
	var total int64
	for name, content := range files {
		if !LeftOut(name) {
			names = append(names, name)
			total += int64(len(content))
		}
	}
	if len(seen) != len(names) {
		t.Fatalf("reports %+v, want %d", seen, len(names))
	}
	reported := []string{}
	var before int64
	for i, p := range seen {
		if p.Index != i+1 || p.Files != len(names) || p.TotalBytes != total || p.Bytes < before || p.Bytes > total {
			t.Fatalf("report %d = %+v (total %d)", i, p, total)
		}
		before = p.Bytes
		reported = append(reported, p.File)
	}
	if want := sortedNames(stringSet(names)); !reflect.DeepEqual(reported, want) {
		t.Fatalf("files %v, want %v", reported, want)
	}
}

func stringSet(names []string) map[string]string {
	set := map[string]string{}
	for _, name := range names {
		set[name] = ""
	}
	return set
}

// A large file reports again at each progress step.
func TestTrackerReportsInsideALargeFile(t *testing.T) {
	var seen []Progress
	tr := &tracker{report: func(p Progress) { seen = append(seen, p) }}
	tr.current.Files, tr.current.TotalBytes = 1, 3*progressStep
	tr.start("model.safetensors")
	for i := 0; i < 6; i++ {
		tr.read(int(progressStep / 2))
	}
	if len(seen) != 4 || seen[3].Bytes != 3*progressStep || seen[3].Index != 1 {
		t.Fatalf("reports %+v", seen)
	}
}

// Without a progress function the check adds no tracker.
func TestRunWithoutProgressHasNoTracker(t *testing.T) {
	ctx := withTracker(context.Background(), nil)
	if trackerOf(ctx) != nil {
		t.Fatal("tracker without a report")
	}
	r := strings.NewReader("x")
	if trackedReader(ctx, r) != r {
		t.Fatal("reader wrapped without a tracker")
	}
}
