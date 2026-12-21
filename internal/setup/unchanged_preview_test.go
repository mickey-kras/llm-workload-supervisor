package setup

import (
	"context"
	"testing"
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
}
