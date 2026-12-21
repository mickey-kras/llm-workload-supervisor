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
	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
	"github.com/mickey-kras/llm-workload-supervisor/internal/supervisor"
)

func TestLegacyOwnedBackstopsResumeOriginalActivation(t *testing.T) {
	for _, phase := range []string{"prefence-missing-record", "prefence-stale-record", "precommit", "postcommit-before-pin", "postcommit-after-pin", "postcommit-fence-cleared"} {
		t.Run(phase, func(t *testing.T) {
			testLegacyOwnedResumeOriginalActivationPhase(t, phase)
		})
	}
}

type legacyOwnedResumeCase struct {
	backend    Backend
	home       string
	request    Request
	a, z       control.WorkloadProfile
	rawA, rawZ []byte
	root       string
}

func testLegacyOwnedResumeOriginalActivationPhase(t *testing.T, phase string) {
	c := newLegacyOwnedResumeCase(t)
	prefence := strings.HasPrefix(phase, "prefence-")
	maintenance := !prefence && phase != "postcommit-fence-cleared"
	c.seedMarkerAndJournal(t, phase, prefence, maintenance)
	c.materializeUnits(t)
	if strings.HasPrefix(phase, "postcommit-") {
		c.commitCatalog(t, maintenance)
	}
	if phase != "prefence-missing-record" {
		c.recordActivation(t, phase)
	}
	decoded := c.decodeAndPreview(t)
	c.verifyBindingPreview(t, decoded)
	c.applyRecovery(t, decoded)
	accepted := c.checkRecovered(t)
	c.reconcileAndPlanUpgrade(t, accepted)
}

func newLegacyOwnedResumeCase(t *testing.T) *legacyOwnedResumeCase {
	t.Helper()
	c := &legacyOwnedResumeCase{}
	c.backend, c.home, c.request = fixture(t)
	c.backend.runCommand = fakeOwnedCommandFor(c.home)
	c.a, c.rawA = preSandboxOwnedFixtureProfile(t, c.home, "a", 9100)
	c.z, c.rawZ = preSandboxOwnedFixtureProfile(t, c.home, "z", 9200)
	c.z.NativeModel.Instance = "z"
	c.request.Catalog = control.Catalog{Version: 2, Profiles: []control.WorkloadProfile{c.a, c.z}}
	if err := Validate(c.request); err != nil {
		t.Fatal(err)
	}
	c.root = filepath.Join(c.home, ".config/llm-workload-supervisor")
	for _, dir := range []string{c.root, filepath.Dir(c.request.Profile.StatePath), ownedUnitDirectory(c.home)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func (c *legacyOwnedResumeCase) units() map[string][]byte {
	return map[string][]byte{c.a.Unit: c.rawA, c.z.Unit: c.rawZ}
}

func (c *legacyOwnedResumeCase) seedMarkerAndJournal(t *testing.T, phase string, prefence, maintenance bool) {
	t.Helper()
	if !prefence {
		if err := deployment.Write(c.request.Profile.StatePath, deployment.Marker{Version: 1, Release: deployment.Release, Maintenance: maintenance}); err != nil {
			t.Fatal(err)
		}
	}
	journalPhase := ownedJournalPending
	if phase == "postcommit-after-pin" || phase == "postcommit-fence-cleared" {
		journalPhase = ownedJournalCommitted
	}
	journal := unitJournal{Version: 1, StatePath: c.request.Profile.StatePath, Writes: map[string]string{c.a.Unit: digest(c.rawA), c.z.Unit: digest(c.rawZ)}, Deletes: map[string]string{}, Phase: journalPhase}
	if err := writeOwnedUnitJournal(c.root, journal); err != nil {
		t.Fatal(err)
	}
}

// Materialize the unit writes that existed when the legacy process crashed.
func (c *legacyOwnedResumeCase) materializeUnits(t *testing.T) {
	t.Helper()
	for unit, raw := range c.units() {
		if err := os.WriteFile(filepath.Join(ownedUnitDirectory(c.home), unit), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func (c *legacyOwnedResumeCase) commitCatalog(t *testing.T, maintenance bool) {
	t.Helper()
	s := openStoreAt(t, c.request.Profile.StatePath)
	snapshot, err := s.ReplaceCatalog(context.Background(), "", c.request.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	if !maintenance {
		if err := initializeIdleState(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	// The fence-cleared case models an idempotent activation of
	// an already accepted catalog, so its original revision remains
	// current without bypassing the normal revision guard.
	if !maintenance {
		c.request.ExpectedRevision = snapshot.Revision
	}
}

func (c *legacyOwnedResumeCase) recordActivation(t *testing.T, phase string) {
	t.Helper()
	recorded := c.request
	if phase == "prefence-stale-record" {
		recorded.Catalog = c.request.Catalog.Clone()
		recorded.Catalog.Profiles[0].Label = "Prior completed activation"
	}
	if err := writeJSON(filepath.Join(c.root, "activation.json"), activation{Request: recorded, Fresh: true}); err != nil {
		t.Fatal(err)
	}
}

func (c *legacyOwnedResumeCase) decodeAndPreview(t *testing.T) Request {
	t.Helper()
	encoded, err := json.Marshal(c.request)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(strings.NewReader(string(encoded)))
	if err != nil || !reflect.DeepEqual(decoded, c.request) {
		t.Fatalf("decode changed recovery request: %v", err)
	}
	preview, err := c.backend.Plan(c.home, decoded)
	if err != nil || !reflect.DeepEqual(preview.Catalog, c.request.Catalog) {
		t.Fatalf("preview rewrote pending activation: %#v %v", preview.Catalog, err)
	}
	return decoded
}

func (c *legacyOwnedResumeCase) verifyBindingPreview(t *testing.T, decoded Request) {
	t.Helper()
	c.backend.makeRuntime = func(got Request) (supervisor.Runtime, error) {
		if !reflect.DeepEqual(got.Catalog, c.request.Catalog) {
			t.Fatal("binding preview saw rewritten catalog")
		}
		return launchPreflightRuntime{verify: func() error { return nil }, preview: func(map[string]string) error { return nil }}, nil
	}
	if err := c.backend.verifyBindings(context.Background(), c.home, decoded); err != nil {
		t.Fatal(err)
	}
}

func (c *legacyOwnedResumeCase) previewUnitProofs(proofs map[string]string) error {
	for unit, expected := range c.units() {
		raw, err := os.ReadFile(filepath.Join(ownedUnitDirectory(c.home), unit))
		if err != nil || digest(raw) != proofs[unit] || digest(raw) != digest(expected) {
			return errors.New("legacy unit proof mismatch")
		}
	}
	return nil
}

func (c *legacyOwnedResumeCase) applyRecovery(t *testing.T, decoded Request) {
	t.Helper()
	c.backend.makeRuntime = func(got Request) (supervisor.Runtime, error) {
		for _, p := range got.Catalog.Profiles {
			if p.NativeModel != nil {
				t.Fatalf("recovery exposed a legacy binding to runtime: %s", p.ID)
			}
		}
		return launchPreflightRuntime{
			verify:  func() error { return errors.New("legacy unit proof missing") },
			preview: c.previewUnitProofs,
		}, nil
	}
	if err := c.backend.Apply(context.Background(), c.home, decoded); err != nil {
		t.Fatalf("exact original retry cannot resume: %v", err)
	}
}

func (c *legacyOwnedResumeCase) checkRecovered(t *testing.T) control.CatalogSnapshot {
	t.Helper()
	accepted, err := ReadCatalog(context.Background(), c.request.Profile.StatePath)
	if err != nil || !reflect.DeepEqual(accepted.Catalog, c.request.Catalog) {
		t.Fatalf("recovery committed changed unit hashes: %#v %v", accepted, err)
	}
	for unit, want := range c.units() {
		raw, err := os.ReadFile(filepath.Join(ownedUnitDirectory(c.home), unit))
		if err != nil || string(raw) != string(want) {
			t.Fatalf("recovery rewrote %s: %v", unit, err)
		}
	}
	marker, err := deployment.Read(c.request.Profile.StatePath)
	if err != nil || marker.Maintenance {
		t.Fatalf("recovery fence: %#v %v", marker, err)
	}
	if _, present, err := readOwnedUnitJournal(c.root); err != nil || present {
		t.Fatalf("journal not retired: %v", err)
	}
	if _, err := os.Stat(filepath.Join(c.root, "activation.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("activation not retired: %v", err)
	}
	return accepted
}

func (c *legacyOwnedResumeCase) reconcileAndPlanUpgrade(t *testing.T, accepted control.CatalogSnapshot) {
	t.Helper()
	// Reconciliation reads the persisted legacy catalog unchanged. The upgrade
	// is a separately reviewed setup operation after recovery has completed.
	c.backend.makeRuntime = func(Request) (supervisor.Runtime, error) { return idleRuntime{}, nil }
	if err := c.backend.Reconcile(context.Background(), c.home); err != nil {
		t.Fatal(err)
	}
	c.backend.makeRuntime = func(Request) (supervisor.Runtime, error) { return idleRuntime{}, nil }
	c.request.ExpectedRevision = accepted.Revision
	upgraded, err := c.backend.Plan(c.home, c.request)
	if err != nil || upgraded.Catalog.Profiles[0].NativeModel.Owned.Conflicts != c.z.Unit {
		t.Fatalf("completed activation did not offer upgrade: %#v %v", upgraded, err)
	}
}

func TestLegacyOwnedPrefenceIncrementalEditReplaysProvenUnits(t *testing.T) {
	backend, home, request := fixture(t)
	a, rawA := preSandboxOwnedFixtureProfile(t, home, "a", 9100)
	oldZ, oldRawZ := preSandboxOwnedFixtureProfile(t, home, "z", 9200)
	oldZ.NativeModel.Instance = "z"
	s := openStoreAt(t, request.Profile.StatePath)
	prior, err := s.ReplaceCatalog(context.Background(), "", control.Catalog{Version: 2, Profiles: []control.WorkloadProfile{a, oldZ}})
	if err != nil {
		t.Fatal(err)
	}
	if err := initializeIdleState(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	s.Close()
	newZ, newRawZ := preSandboxOwnedFixtureProfile(t, home, "z", 9300)
	newZ.NativeModel.Instance = "z"
	request.Catalog = control.Catalog{Version: 2, Profiles: []control.WorkloadProfile{a, newZ}}
	request.ExpectedRevision = prior.Revision
	plan, err := backend.planOwnedUnits(request, prior, home)
	if err != nil {
		t.Fatal(err)
	}
	journal := newOwnedUnitJournal(plan, request.Profile.StatePath)
	if len(journal.Writes) != 2 || journal.Writes[a.Unit] != digest(rawA) || journal.Writes[newZ.Unit] != digest(newRawZ) {
		t.Fatal("incremental plan did not journal unchanged and edited units", journal)
	}
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeOwnedUnitJournal(root, journal); err != nil {
		t.Fatal(err)
	}
	if err := backend.applyOwnedUnitWrites(context.Background(), home, plan, journal); err != nil {
		t.Fatal(err)
	}
	preview, err := backend.Plan(home, request)
	if err != nil || !reflect.DeepEqual(preview.Catalog, request.Catalog) {
		t.Fatalf("incremental retry preview: %v", err)
	}
	// The existing recovery guard must restore the accepted prior bytes before
	// the unchanged legacy request reapplies its edited unit.
	restored := false
	delegate := fakeOwnedCommandFor(home)
	backend.runCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if len(args) > 1 && args[1] == "daemon-reload" && !restored {
			raw, err := os.ReadFile(filepath.Join(ownedUnitDirectory(home), oldZ.Unit))
			checkRestoredPrior(t, err, raw, oldRawZ)
			restored = true
		}
		return delegate(ctx, name, args...)
	}
	if err := backend.Apply(context.Background(), home, request); err != nil {
		t.Fatalf("incremental retry apply: %v", err)
	}
	if !restored {
		t.Fatal("retry bypassed pending write recovery")
	}
	accepted, err := ReadCatalog(context.Background(), request.Profile.StatePath)
	if err != nil || !reflect.DeepEqual(accepted.Catalog, request.Catalog) {
		t.Fatalf("incremental retry changed legacy spec: %v", err)
	}
	for unit, want := range map[string][]byte{a.Unit: rawA, newZ.Unit: newRawZ} {
		checkIncrementalUnit(t, home, unit, want)
	}
}

func checkRestoredPrior(t *testing.T, err error, raw []byte, oldRawZ []byte) {
	t.Helper()
	if err != nil || string(raw) != string(oldRawZ) {
		t.Fatalf("accepted prior not restored before replay: %v", err)
	}
}

func checkIncrementalUnit(t *testing.T, home string, unit string, want []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(ownedUnitDirectory(home), unit))
	if err != nil || string(raw) != string(want) {
		t.Fatalf("incremental retry unit %s: %v", unit, err)
	}
}

func TestLegacyOwnedPrefenceJournalProofGuards(t *testing.T) {
	for _, scenario := range []string{"matching-writes", "missing-unit", "extra-unit", "changed-digest", "foreign-state", "foreign-file", "fenced-different-request"} {
		t.Run(scenario, func(t *testing.T) {
			checkLegacyProof(t, scenario)
		})
	}
}

func checkLegacyProof(t *testing.T, scenario string) {
	t.Helper()
	backend, home, request := fixture(t)
	backend.runCommand = fakeOwnedCommandFor(home)
	a, rawA := preSandboxOwnedFixtureProfile(t, home, "a", 9100)
	z, rawZ := preSandboxOwnedFixtureProfile(t, home, "z", 9200)
	z.NativeModel.Instance = "z"
	request.Catalog = control.Catalog{Version: 2, Profiles: []control.WorkloadProfile{a, z}}
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	for _, dir := range []string{root, filepath.Dir(request.Profile.StatePath), ownedUnitDirectory(home)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	journal := unitJournal{Version: 1, StatePath: request.Profile.StatePath, Writes: map[string]string{a.Unit: digest(rawA), z.Unit: digest(rawZ)}, Deletes: map[string]string{}, Phase: ownedJournalPending}
	switch scenario {
	case "missing-unit":
		delete(journal.Writes, z.Unit)
	case "extra-unit":
		journal.Writes["lws-owned-extra.service"] = strings.Repeat("a", 64)
	case "changed-digest":
		journal.Writes[a.Unit] = strings.Repeat("a", 64)
	case "foreign-state":
		journal.StatePath = filepath.Join(home, "other.db")
	case "fenced-different-request":
		if err := writeJSON(filepath.Join(root, "activation.json"), activation{Request: request, Fresh: true}); err != nil {
			t.Fatal(err)
		}
		if err := deployment.Write(request.Profile.StatePath, deployment.Marker{Version: 1, Release: deployment.Release, Maintenance: true}); err != nil {
			t.Fatal(err)
		}
		request.Catalog = request.Catalog.Clone()
		request.Catalog.Profiles[0].Label = "Different request, same unit writes"
	}
	if err := writeOwnedUnitJournal(root, journal); err != nil {
		t.Fatal(err)
	}
	if scenario == "fenced-different-request" {
		checkActivationEquality(t, backend, home, request)
		return
	}
	if scenario == "foreign-file" {
		foreign := []byte("foreign content")
		path := filepath.Join(ownedUnitDirectory(home), a.Unit)
		if err := os.WriteFile(path, foreign, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ownedUnitDirectory(home), z.Unit), rawZ, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := backend.Plan(home, request); !errors.Is(err, ErrOwnedUnitCollision) {
			t.Fatalf("foreign file preview: %v", err)
		}
		if err := backend.Apply(context.Background(), home, request); !errors.Is(err, ErrOwnedUnitModified) {
			t.Fatalf("foreign file recovery: %v", err)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(foreign) {
			t.Fatalf("foreign file changed: %v", err)
		}
		checkForeignJournal(t, root)
		return
	}
	checkLegacyDependencies(t, home, request, scenario, z, backend)
}

func checkActivationEquality(t *testing.T, backend Backend, home string, request Request) {
	t.Helper()
	if _, err := backend.Plan(home, request); err == nil || !strings.Contains(err.Error(), "original request") {
		t.Fatalf("unit proofs bypassed activation equality: %v", err)
	}
	if err := backend.Apply(context.Background(), home, request); err == nil || !strings.Contains(err.Error(), "original request") {
		t.Fatalf("unit proofs bypassed apply equality: %v", err)
	}
}

func checkForeignJournal(t *testing.T, root string) {
	t.Helper()
	if _, present, err := readOwnedUnitJournal(root); err != nil || !present {
		t.Fatalf("foreign proof failure consumed journal: %v", err)
	}
}

func checkLegacyDependencies(t *testing.T, home string, request Request, scenario string, z control.WorkloadProfile, backend Backend) {
	t.Helper()
	prepared, err := prepareOwnedBackstopsForActivation(home, request)
	if err != nil {
		t.Fatal(err)
	}
	if scenario == "matching-writes" || scenario == "missing-unit" {
		if !reflect.DeepEqual(prepared, request) {
			t.Fatal("matching legacy writes derived dependencies")
		}
	} else {
		if prepared.Catalog.Profiles[0].NativeModel.Owned.Conflicts != z.Unit {
			t.Fatal("unproven retry suppressed normal derivation")
		}
	}
	if scenario == "foreign-state" {
		if err := backend.Apply(context.Background(), home, request); !errors.Is(err, ErrOwnedJournalStateMismatch) {
			t.Fatalf("foreign journal consumed: %v", err)
		}
	}
}

func TestLegacyOwnedRetryWithModelPathUnsupportedBySandbox(t *testing.T) {
	for _, fenced := range []bool{false, true} {
		name := "unit journal"
		if fenced {
			name = "maintenance fence"
		}
		t.Run(name, func(t *testing.T) {
			testLegacyOwnedRetryUnsupportedModelPath(t, fenced)
		})
	}
}

func testLegacyOwnedRetryUnsupportedModelPath(t *testing.T, fenced bool) {
	backend, home, request := fixture(t)
	backend.runCommand = fakeOwnedCommandFor(home)
	legacy, _ := preSandboxOwnedFixtureProfile(t, home, "vision", 9100)
	model := filepath.Join(home, "models", "org:model")
	legacy.NativeModel.Owned.ModelPath = model
	legacy.NativeModel.Model = model
	legacy.NativeModel.ChatTemplate = filepath.Join(model, ownedChatTemplateName)
	refingerprint(t, &legacy)
	request.Catalog = control.Catalog{Version: control.CatalogVersionOwned, Profiles: []control.WorkloadProfile{legacy}}

	if _, err := backend.Plan(home, request); !errors.Is(err, gpuruntime.ErrOwnedRender) {
		t.Fatalf("fresh setup allowed a model path that cannot be sandboxed: %v", err)
	}
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := ownedRenderChecked(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ownedUnitDirectory(home), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy.NativeModel.LaunchFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if fenced {
		legacyOwnedRetryFenceActivation(t, &backend, home, root, request)
	} else {
		journal := unitJournal{Version: 1, StatePath: request.Profile.StatePath, Writes: map[string]string{legacy.Unit: legacy.NativeModel.LaunchSHA256}, Deletes: map[string]string{}, Phase: ownedJournalPending}
		if err := writeOwnedUnitJournal(root, journal); err != nil {
			t.Fatal(err)
		}
	}
	if err := backend.Apply(t.Context(), home, request); err != nil {
		t.Fatalf("exact legacy recovery did not finish: %v", err)
	}
	if got := acceptedRevision(t, request).Catalog; !reflect.DeepEqual(got, request.Catalog) {
		t.Fatal("recovery changed the historical catalog")
	}
}

func legacyOwnedRetryFenceActivation(t *testing.T, backend *Backend, home, root string, request Request) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(request.Profile.StatePath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := deployment.Write(request.Profile.StatePath, deployment.Marker{Version: 1, Release: deployment.Release, Maintenance: true}); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(root, "activation.json"), activation{Request: request, Fresh: true}); err != nil {
		t.Fatal(err)
	}
	stale := request
	stale.Catalog = stale.Catalog.Clone()
	stale.Catalog.Profiles[0].Label = "Different plan"
	if _, err := backend.Plan(home, stale); err == nil || !strings.Contains(err.Error(), "must resume its original request") {
		t.Fatalf("maintenance accepted a different plan: %v", err)
	}
}
