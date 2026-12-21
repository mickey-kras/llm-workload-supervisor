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
// release, the accepted catalog is equal, no managed unit changes, and no
// activation is interrupted. A missing operator profile or state database
// means a first activation.
func activeSetupMatches(home string, profile Profile, catalog control.Catalog, unitsUnchanged bool) (bool, error) {
	if !unitsUnchanged {
		return false, nil
	}
	data, err := privateRead(filepath.Join(home, ".config/llm-workload-supervisor/operator.json"))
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
	if _, err := os.Stat(profile.StatePath); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	// An interrupted activation must run again to clear its fence.
	marker, err := deployment.Read(profile.StatePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if marker.Maintenance {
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
