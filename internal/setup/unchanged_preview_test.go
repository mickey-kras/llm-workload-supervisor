package setup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
)

// A request equal to the active setup is marked unchanged, so the setup
// client does not apply it again. Any change to the catalog or the profile
// clears the mark, and so does a first activation.
func TestPlanMarksTheActiveSetupUnchanged(t *testing.T) {
	backend, home, r := fixture(t)
	preview, err := backend.Plan(home, r)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Unchanged {
		t.Fatal("a first activation is marked unchanged")
	}
	backend.runCommand = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	if err := backend.Apply(context.Background(), home, r); err != nil {
		t.Fatal(err)
	}
	r.ExpectedRevision = acceptedRevision(t, r).Revision
	if preview, err = backend.Plan(home, r); err != nil || !preview.Unchanged {
		t.Fatalf("the active setup = %+v, %v; want unchanged", preview.Unchanged, err)
	}
	label := r
	label.Catalog.Profiles = append(label.Catalog.Profiles[:0:0], r.Catalog.Profiles...)
	label.Catalog.Profiles[0].Label = "Changed"
	if preview, err = backend.Plan(home, label); err != nil || preview.Unchanged {
		t.Fatalf("a changed label = %+v, %v; want changed", preview.Unchanged, err)
	}
	gpu := r
	gpu.Profile.GPUIndex = 1
	if preview, err = backend.Plan(home, gpu); err != nil || preview.Unchanged {
		t.Fatalf("a changed GPU index = %+v, %v; want changed", preview.Unchanged, err)
	}
	// Any record of an unfinished apply needs apply to run for its recovery.
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	// A crash after the catalog commit leaves a committed owned-unit journal.
	if err := writeOwnedUnitJournal(root, unitJournal{Version: 1, StatePath: r.Profile.StatePath, Writes: map[string]string{}, Deletes: map[string]string{}, Phase: ownedJournalCommitted}); err != nil {
		t.Fatal(err)
	}
	if preview, err = backend.Plan(home, r); err != nil || preview.Unchanged {
		t.Fatalf("with a committed owned-unit journal = %+v, %v; want changed", preview.Unchanged, err)
	}
	if err := clearOwnedUnitJournal(root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"activation.json", journalName} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if preview, err = backend.Plan(home, r); err != nil || preview.Unchanged {
			t.Fatalf("with %s = %+v, %v; want changed", name, preview.Unchanged, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	// A deployment marker of another release, or in maintenance, needs apply.
	marker, err := deployment.Read(r.Profile.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, skewed := range []deployment.Marker{{Version: marker.Version, Release: "0.0.1"}, {Version: marker.Version, Release: marker.Release, Maintenance: true}} {
		if err := deployment.Write(r.Profile.StatePath, skewed); err != nil {
			t.Fatal(err)
		}
		// Plan may refuse a marker in maintenance; it must never call it unchanged.
		if preview, err = backend.Plan(home, r); err == nil && preview.Unchanged {
			t.Fatalf("with marker %+v = unchanged; want changed", skewed)
		}
	}
	if err := deployment.Write(r.Profile.StatePath, marker); err != nil {
		t.Fatal(err)
	}
	if preview, err = backend.Plan(home, r); err != nil || !preview.Unchanged {
		t.Fatalf("restored marker = %+v, %v; want unchanged", preview.Unchanged, err)
	}
}
