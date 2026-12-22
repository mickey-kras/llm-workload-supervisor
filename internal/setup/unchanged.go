package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
)

// activeSetupMatches reports whether an apply of profile and catalog would
// write the active setup again: operator.json holds the same profile of this
// release, the deployment marker activates this release outside maintenance,
// the accepted catalog is equal, and no managed unit changes. Any record of
// an unfinished apply (activation, transaction or owned-unit journal) needs
// apply to run for its recovery. A first activation is never unchanged.
func activeSetupMatches(home string, profile Profile, catalog control.Catalog, unitsUnchanged bool) (bool, error) {
	if !unitsUnchanged {
		return false, nil
	}
	root := filepath.Join(home, ".config/llm-workload-supervisor")
	data, err := privateRead(filepath.Join(root, "operator.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	want, err := json.Marshal(profile)
	if err != nil || !bytes.Equal(data, want) {
		return false, err
	}
	for _, name := range []string{"activation.json", journalName, ownedUnitJournalName} {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
	}
	if deployment.Check(profile.StatePath, profile.ActivatedRelease) != nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snapshot, err := ReadCatalog(ctx, profile.StatePath)
	if err != nil {
		return false, err
	}
	return snapshot.Revision != "" && reflect.DeepEqual(snapshot.Catalog, catalog), nil
}
