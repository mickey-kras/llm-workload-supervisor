package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
	"github.com/mickey-kras/llm-workload-supervisor/internal/supervisor"
)

func TestLegacyOwnedPrunedJournalAfterActualAbort(t *testing.T) {
	for _, scenario := range []string{"fresh", "incremental-unchanged", "incremental-add", "incremental-edits-both"} {
		t.Run(scenario, func(t *testing.T) {
			checkPrunedJournalRetry(t, scenario)
		})
	}
}

func checkPrunedJournalRetry(t *testing.T, scenario string) {
	t.Helper()
	ctx := context.Background()
	backend, home, request := fixture(t)
	backend.runCommand = fakeOwnedCommandFor(home)
	a, rawA := preSandboxOwnedFixtureProfile(t, home, "a", 9100)
	z, rawZ := preSandboxOwnedFixtureProfile(t, home, "z", 9200)
	z.NativeModel.Instance = "z"
	prior := control.CatalogSnapshot{}
	oldRawA := rawA
	if scenario != "fresh" {
		s := openStoreAt(t, request.Profile.StatePath)
		var err error
		priorProfiles := []control.WorkloadProfile{a, z}
		priorFiles := map[string][]byte{a.Unit: rawA, z.Unit: rawZ}
		if scenario == "incremental-add" {
			priorProfiles = []control.WorkloadProfile{a}
			delete(priorFiles, z.Unit)
		}
		prior, err = s.ReplaceCatalog(ctx, "", control.Catalog{Version: 2, Profiles: priorProfiles})
		if err != nil {
			t.Fatal(err)
		}
		if err := initializeIdleState(ctx, s); err != nil {
			t.Fatal(err)
		}
		s.Close()
		if err := os.MkdirAll(ownedUnitDirectory(home), 0700); err != nil {
			t.Fatal(err)
		}
		for unit, raw := range priorFiles {
			if err := os.WriteFile(filepath.Join(ownedUnitDirectory(home), unit), raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
		a, rawA = preSandboxOwnedFixtureProfile(t, home, "a", 9300)
		if scenario == "incremental-edits-both" {
			z, rawZ = preSandboxOwnedFixtureProfile(t, home, "z", 9400)
			z.NativeModel.Instance = "z"
		}
		request.ExpectedRevision = prior.Revision
	}
	request.Catalog = control.Catalog{Version: 2, Profiles: []control.WorkloadProfile{a, z}}
	plan, err := backend.planOwnedUnits(request, prior, home)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	journal := newOwnedUnitJournal(plan, request.Profile.StatePath)
	if err := writeOwnedUnitJournal(root, journal); err != nil {
		t.Fatal(err)
	}
	originalWrite, originalStat := ownedAtomicWrite, ownedStat
	t.Cleanup(func() { ownedAtomicWrite, ownedStat = originalWrite, originalStat })
	injected := errors.New("injected unit write failure")
	if scenario != "incremental-unchanged" {
		injectUnitWriteFailure(home, z, injected, originalWrite)
	}
	writeErr := backend.applyOwnedUnitWrites(ctx, home, plan, journal)
	ownedAtomicWrite = originalWrite
	checkWriteFailure(t, scenario, writeErr, injected)
	checkLandedWrites(t, plan, a, z)
	injectRollbackFailure(scenario, home, a, originalStat, originalWrite)
	abortErr := backend.abortOwnedUnitWrites(ctx, home, root, request, plan, injected)
	ownedAtomicWrite, ownedStat = originalWrite, originalStat
	checkRetainedRollback(t, abortErr, injected)
	pruned, present, err := readOwnedUnitJournal(root)
	checkPrunedJournal(t, err, present, pruned, a, rawA)
	preview, err := backend.Plan(home, request)
	checkPrunedPreview(t, err, preview, request)
	recovered := false
	delegate := fakeOwnedCommandFor(home)
	backend.runCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if len(args) > 1 && args[1] == "daemon-reload" && !recovered {
			raw, err := os.ReadFile(filepath.Join(ownedUnitDirectory(home), a.Unit))
			checkPendingWriteRollback(t, scenario, err, raw, oldRawA)
			recovered = true
		}
		return delegate(ctx, name, args...)
	}
	if err := backend.Apply(ctx, home, request); err != nil {
		t.Fatalf("pruned legacy apply: %v", err)
	}
	if !recovered {
		t.Fatal("pending write recovery skipped")
	}
	accepted, err := ReadCatalog(ctx, request.Profile.StatePath)
	checkLegacyCatalog(t, err, accepted, request)
	for unit, want := range map[string][]byte{a.Unit: rawA, z.Unit: rawZ} {
		checkReplayedUnit(t, home, unit, want)
	}
}

func injectUnitWriteFailure(home string, z control.WorkloadProfile, injected error, originalWrite func(path string, data []byte) error) {
	ownedAtomicWrite = func(path string, raw []byte) error {
		if path == filepath.Join(ownedUnitDirectory(home), z.Unit) {
			return injected
		}
		return originalWrite(path, raw)
	}
}

func checkWriteFailure(t *testing.T, scenario string, writeErr error, injected error) {
	t.Helper()
	if scenario != "incremental-unchanged" && !errors.Is(writeErr, injected) {
		t.Fatalf("write failure: %v", writeErr)
	}
	if scenario == "incremental-unchanged" && writeErr != nil {
		t.Fatal(writeErr)
	}
}

func checkLandedWrites(t *testing.T, plan unitPlan, a control.WorkloadProfile, z control.WorkloadProfile) {
	t.Helper()
	if !plan.written[a.Unit] || plan.written[z.Unit] {
		t.Fatalf("unexpected landed writes: %#v", plan.written)
	}
}

func injectRollbackFailure(scenario string, home string, a control.WorkloadProfile, originalStat func(name string) (os.FileInfo, error), originalWrite func(path string, data []byte) error) {
	rollbackErr := errors.New("injected rollback failure")
	if scenario == "fresh" {
		ownedStat = func(path string) (os.FileInfo, error) {
			if path == filepath.Join(ownedUnitDirectory(home), a.Unit) {
				return nil, rollbackErr
			}
			return originalStat(path)
		}
	} else {
		ownedAtomicWrite = func(path string, raw []byte) error {
			if path == filepath.Join(ownedUnitDirectory(home), a.Unit) {
				return rollbackErr
			}
			return originalWrite(path, raw)
		}
	}
}

func checkRetainedRollback(t *testing.T, abortErr error, injected error) {
	t.Helper()
	if !errors.Is(abortErr, injected) || !errors.Is(abortErr, ErrOwnedUnitCollision) {
		t.Fatalf("abort did not retain failed rollback: %v", abortErr)
	}
}

func checkPrunedJournal(t *testing.T, err error, present bool, pruned unitJournal, a control.WorkloadProfile, rawA []byte) {
	t.Helper()
	if err != nil || !present || len(pruned.Writes) != 1 || pruned.Writes[a.Unit] != digest(rawA) {
		t.Fatalf("pruned journal: %#v %v", pruned, err)
	}
}

func checkPrunedPreview(t *testing.T, err error, preview Preview, request Request) {
	t.Helper()
	if err != nil || !reflect.DeepEqual(preview.Catalog, request.Catalog) {
		t.Fatalf("pruned legacy preview: %v", err)
	}
}

func checkPendingWriteRollback(t *testing.T, scenario string, err error, raw []byte, oldRawA []byte) {
	t.Helper()
	if scenario == "fresh" {
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fresh pending write not removed: %v", err)
		}
	} else if err != nil || string(raw) != string(oldRawA) {
		t.Fatalf("accepted bytes not restored: %v", err)
	}
}

func checkLegacyCatalog(t *testing.T, err error, accepted control.CatalogSnapshot, request Request) {
	t.Helper()
	if err != nil || !reflect.DeepEqual(accepted.Catalog, request.Catalog) {
		t.Fatalf("legacy catalog changed: %v", err)
	}
}

func checkReplayedUnit(t *testing.T, home string, unit string, want []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(ownedUnitDirectory(home), unit))
	if err != nil || string(raw) != string(want) {
		t.Fatalf("replayed unit %s: %v", unit, err)
	}
}

func TestDerivedOwnedOriginalRequestAfterActualPrecommitFailure(t *testing.T) {
	for _, scenario := range []string{"fresh", "incremental-peer-add"} {
		t.Run(scenario, func(t *testing.T) {
			checkPrecommitRetry(t, scenario)
		})
	}
}

func checkPrecommitRetry(t *testing.T, scenario string) {
	t.Helper()
	ctx := context.Background()
	backend, home, request := fixture(t)
	backend.runCommand = fakeOwnedCommandFor(home)
	a, _ := ownedFixtureProfile(t, home, "a", 9100)
	z, _ := ownedFixtureProfile(t, home, "z", 9200)
	z.NativeModel.Instance = "z"
	request.Catalog = control.Catalog{Version: control.CatalogVersionArtifactSandbox, Profiles: []control.WorkloadProfile{a, z}}
	var priorCatalog control.Catalog
	if scenario == "incremental-peer-add" {
		initial := request
		initial.Catalog = control.Catalog{Version: control.CatalogVersionArtifactSandbox, Profiles: []control.WorkloadProfile{a}}
		if err := backend.Apply(ctx, home, initial); err != nil {
			t.Fatal(err)
		}
		accepted, err := ReadCatalog(ctx, request.Profile.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		request.ExpectedRevision = accepted.Revision
		priorCatalog = accepted.Catalog.Clone()
	}
	candidate, err := prepareOwnedBackstops(request)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(candidate, request) {
		t.Fatal("fixture did not derive dependencies")
	}
	injected := errors.New("injected precommit failure")
	backend.makeRuntime = func(got Request) (supervisor.Runtime, error) {
		return precommitRuntime(request, got, candidate, injected)
	}
	if err := backend.Apply(ctx, home, request); !errors.Is(err, injected) {
		t.Fatalf("precommit interruption: %v", err)
	}
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	saved, err := privateRead(filepath.Join(root, "activation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var progress activation
	if err := json.Unmarshal(saved, &progress); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(progress.Request, candidate) {
		t.Fatal("activation did not record normalized request")
	}
	marker, err := deployment.Read(request.Profile.StatePath)
	checkEnteredMaintenance(t, err, marker)
	checkChangedPreview(t, request, backend, home, ctx)
	after, err := privateRead(filepath.Join(root, "activation.json"))
	checkRejectedActivation(t, err, after, saved)
	encoded, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(strings.NewReader(string(encoded)))
	checkReviewedDecode(t, err, decoded, request)
	candidateSeen, priorSeen := 0, 0
	applying := false
	backend.makeRuntime = func(got Request) (supervisor.Runtime, error) {
		if reflect.DeepEqual(got.Catalog, candidate.Catalog) {
			candidateSeen++
		} else if applying && scenario == "incremental-peer-add" && reflect.DeepEqual(got.Catalog, priorCatalog) {
			priorSeen++
		} else {
			t.Fatal("retry selected an unexpected runtime catalog")
		}
		return launchPreflightRuntime{verify: func() error { return nil }, preview: func(map[string]string) error { return nil }}, nil
	}
	preview, err := backend.Plan(home, decoded)
	checkRetryPreview(t, err, preview, candidate)
	if err := backend.verifyBindings(ctx, home, decoded); err != nil {
		t.Fatal(err)
	}
	candidateSeen, priorSeen = 0, 0
	applying = true
	if err := backend.Apply(ctx, home, decoded); err != nil {
		t.Fatalf("reviewed request retry apply: %v", err)
	}
	if candidateSeen == 0 {
		t.Fatal("apply did not verify the recorded candidate catalog")
	}
	checkAcceptedRelease(t, scenario, priorSeen)
	accepted, err := ReadCatalog(ctx, request.Profile.StatePath)
	if err != nil || !reflect.DeepEqual(accepted.Catalog, candidate.Catalog) {
		t.Fatalf("normalized recovery catalog: %v", err)
	}
	checkRecoveredUnits(t, candidate, home, root)
	marker, err = deployment.Read(request.Profile.StatePath)
	checkRetryMaintenance(t, err, marker)
}

func precommitRuntime(request Request, got Request, candidate Request, injected error) (supervisor.Runtime, error) {
	return launchPreflightRuntime{verify: func() error {
		marker, err := deployment.Read(request.Profile.StatePath)
		if err == nil && marker.Maintenance && reflect.DeepEqual(got.Catalog, candidate.Catalog) {
			return injected
		}
		return nil
	}, preview: func(map[string]string) error { return nil }}, nil
}

func checkEnteredMaintenance(t *testing.T, err error, marker deployment.Marker) {
	t.Helper()
	if err != nil || !marker.Maintenance {
		t.Fatalf("maintenance not entered: %#v %v", marker, err)
	}
}

func checkChangedPreview(t *testing.T, request Request, backend Backend, home string, ctx context.Context) {
	t.Helper()
	changed := request
	changed.Catalog = request.Catalog.Clone()
	changed.Catalog.Profiles[0].Label = "Changed reviewed request"
	if _, err := backend.Plan(home, changed); err == nil || !strings.Contains(err.Error(), "original request") {
		t.Fatalf("changed preview bypassed equality: %v", err)
	}
	if err := backend.Apply(ctx, home, changed); err == nil || !strings.Contains(err.Error(), "original request") {
		t.Fatalf("changed apply bypassed equality: %v", err)
	}
}

func checkRejectedActivation(t *testing.T, err error, after []byte, saved []byte) {
	t.Helper()
	if err != nil || string(after) != string(saved) {
		t.Fatalf("rejected request changed activation: %v", err)
	}
}

func checkReviewedDecode(t *testing.T, err error, decoded Request, request Request) {
	t.Helper()
	if err != nil || !reflect.DeepEqual(decoded, request) {
		t.Fatalf("decode changed reviewed request: %v", err)
	}
}

func checkRetryPreview(t *testing.T, err error, preview Preview, candidate Request) {
	t.Helper()
	if err != nil || !reflect.DeepEqual(preview.Catalog, candidate.Catalog) {
		t.Fatalf("reviewed request retry preview: %v", err)
	}
}

func checkAcceptedRelease(t *testing.T, scenario string, priorSeen int) {
	t.Helper()
	if scenario == "incremental-peer-add" && priorSeen == 0 {
		t.Fatal("apply did not verify release of the accepted prior catalog")
	}
}

func checkRecoveredUnits(t *testing.T, candidate Request, home string, root string) {
	t.Helper()
	for _, p := range candidate.Catalog.Profiles {
		want, err := ownedRenderChecked(p)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(ownedUnitDirectory(home), p.Unit))
		if err != nil || string(raw) != string(want) {
			t.Fatalf("recovered unit %s: %v", p.Unit, err)
		}
	}
	if _, present, err := readOwnedUnitJournal(root); err != nil || present {
		t.Fatalf("retry journal remains: %v", err)
	}
}

func checkRetryMaintenance(t *testing.T, err error, marker deployment.Marker) {
	t.Helper()
	if err != nil || marker.Maintenance {
		t.Fatalf("retry maintenance remains: %#v %v", marker, err)
	}
}

func TestLegacyOwnedPrunedJournalOmittedPeerProofGuards(t *testing.T) {
	for _, scenario := range []string{"changed-spec", "new-unit", "foreign-file", "foreign-new-file"} {
		t.Run(scenario, func(t *testing.T) {
			checkOmittedPeerProof(t, scenario)
		})
	}
}

func checkOmittedPeerProof(t *testing.T, scenario string) {
	t.Helper()
	ctx := context.Background()
	backend, home, request := fixture(t)
	backend.runCommand = fakeOwnedCommandFor(home)
	a, rawA := preSandboxOwnedFixtureProfile(t, home, "a", 9100)
	z, rawZ := preSandboxOwnedFixtureProfile(t, home, "z", 9200)
	z.NativeModel.Instance = "z"
	s := openStoreAt(t, request.Profile.StatePath)
	accepted, err := s.ReplaceCatalog(ctx, "", control.Catalog{Version: 2, Profiles: []control.WorkloadProfile{a, z}})
	if err != nil {
		t.Fatal(err)
	}
	if err := initializeIdleState(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Close()
	request.ExpectedRevision = accepted.Revision
	request.Catalog = accepted.Catalog.Clone()
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	for _, dir := range []string{root, ownedUnitDirectory(home)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for unit, raw := range map[string][]byte{a.Unit: rawA, z.Unit: rawZ} {
		if err := os.WriteFile(filepath.Join(ownedUnitDirectory(home), unit), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	journal := unitJournal{Version: 1, StatePath: request.Profile.StatePath, Writes: map[string]string{a.Unit: digest(rawA)}, Deletes: map[string]string{}, Phase: ownedJournalPending}
	if err := writeOwnedUnitJournal(root, journal); err != nil {
		t.Fatal(err)
	}
	foreign := []byte("foreign unjournaled content")
	foreignPath := filepath.Join(ownedUnitDirectory(home), z.Unit)
	switch scenario {
	case "changed-spec":
		changed, _ := preSandboxOwnedFixtureProfile(t, home, "z", 9400)
		changed.NativeModel.Instance = "z"
		request.Catalog.Profiles[1] = changed
	case "new-unit", "foreign-new-file":
		added, _ := preSandboxOwnedFixtureProfile(t, home, "extra", 9400)
		added.NativeModel.Instance = "extra"
		request.Catalog.Profiles = append(request.Catalog.Profiles, added)
		if scenario == "foreign-new-file" {
			foreignPath = filepath.Join(ownedUnitDirectory(home), added.Unit)
			if err := os.WriteFile(foreignPath, foreign, 0600); err != nil {
				t.Fatal(err)
			}
		}
	case "foreign-file":
		if err := os.WriteFile(foreignPath, foreign, 0600); err != nil {
			t.Fatal(err)
		}
	}
	prepared, err := prepareOwnedBackstopsForActivation(home, request)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(scenario, "foreign-") {
		if !reflect.DeepEqual(prepared, request) {
			t.Fatal("proven unwritten peer changed retry renders")
		}
		return
	}
	if prepared.Catalog.Profiles[0].NativeModel.Owned.Conflicts == "" {
		t.Fatal("foreign omitted unit suppressed derivation")
	}
	if strings.HasPrefix(scenario, "foreign-") {
		checkOmittedFilePreview(t, backend, home, request, ctx)
		checkOmittedFile(t, foreignPath, foreign)
	}
}

func checkOmittedFilePreview(t *testing.T, backend Backend, home string, request Request, ctx context.Context) {
	t.Helper()
	if _, err := backend.Plan(home, request); !errors.Is(err, ErrOwnedUnitCollision) {
		t.Fatalf("foreign omitted file preview: %v", err)
	}
	if err := backend.Apply(ctx, home, request); !errors.Is(err, ErrOwnedUnitCollision) {
		t.Fatalf("foreign omitted file apply: %v", err)
	}
}

func checkOmittedFile(t *testing.T, foreignPath string, foreign []byte) {
	t.Helper()
	raw, err := os.ReadFile(foreignPath)
	if err != nil || string(raw) != string(foreign) {
		t.Fatalf("foreign omitted file changed: %v", err)
	}
}
