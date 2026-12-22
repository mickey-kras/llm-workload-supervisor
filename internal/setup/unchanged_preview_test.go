package setup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
)

// activeSetup applies the fixture request and returns it with the accepted
// revision, so a Plan of the same request matches the active setup.
func activeSetup(t *testing.T) (Backend, string, Request) {
	t.Helper()
	backend, home, r := fixture(t)
	wantUnchanged(t, backend, home, r, false, "a first activation")
	backend.runCommand = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	if err := backend.Apply(context.Background(), home, r); err != nil {
		t.Fatal(err)
	}
	r.ExpectedRevision = acceptedRevision(t, r).Revision
	wantUnchanged(t, backend, home, r, true, "the active setup")
	return backend, home, r
}

// wantUnchanged fails the test unless Plan succeeds with the given mark.
func wantUnchanged(t *testing.T, backend Backend, home string, r Request, want bool, what string) {
	t.Helper()
	preview, err := backend.Plan(home, r)
	if err != nil || preview.Unchanged != want {
		t.Fatalf("%s: unchanged = %v, %v; want %v", what, preview.Unchanged, err, want)
	}
}

// A request equal to the active setup is marked unchanged, so the setup
// client does not apply it again. Any change to the catalog or the profile
// clears the mark, and so does a first activation.
func TestPlanMarksTheActiveSetupUnchanged(t *testing.T) {
	backend, home, r := activeSetup(t)
	label := r
	label.Catalog.Profiles = append(label.Catalog.Profiles[:0:0], r.Catalog.Profiles...)
	label.Catalog.Profiles[0].Label = "Changed"
	wantUnchanged(t, backend, home, label, false, "a changed label")
	gpu := r
	gpu.Profile.GPUIndex = 1
	wantUnchanged(t, backend, home, gpu, false, "a changed GPU index")
}

// Any record of an unfinished apply needs apply to run for its recovery.
func TestPlanNeedsApplyAfterAnUnfinishedApply(t *testing.T) {
	backend, home, r := activeSetup(t)
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	// A crash after the catalog commit leaves a committed owned-unit journal.
	if err := writeOwnedUnitJournal(root, unitJournal{Version: 1, StatePath: r.Profile.StatePath, Writes: map[string]string{}, Deletes: map[string]string{}, Phase: ownedJournalCommitted}); err != nil {
		t.Fatal(err)
	}
	wantUnchanged(t, backend, home, r, false, "a committed owned-unit journal")
	if err := clearOwnedUnitJournal(root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"activation.json", journalName} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantUnchanged(t, backend, home, r, false, name)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	wantUnchanged(t, backend, home, r, true, "after the records are gone")
}

// A deployment marker of another release, or in maintenance, needs apply.
func TestPlanNeedsApplyForAnotherDeploymentMarker(t *testing.T) {
	backend, home, r := activeSetup(t)
	marker, err := deployment.Read(r.Profile.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, skewed := range []deployment.Marker{{Version: marker.Version, Release: "0.0.1"}, {Version: marker.Version, Release: marker.Release, Maintenance: true}} {
		if err := deployment.Write(r.Profile.StatePath, skewed); err != nil {
			t.Fatal(err)
		}
		// Plan may refuse a marker in maintenance; it must never call it unchanged.
		if preview, err := backend.Plan(home, r); err == nil && preview.Unchanged {
			t.Fatalf("with marker %+v = unchanged; want changed", skewed)
		}
	}
	if err := deployment.Write(r.Profile.StatePath, marker); err != nil {
		t.Fatal(err)
	}
	wantUnchanged(t, backend, home, r, true, "the restored marker")
}
