package runtime

import (
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

func TestOwnedBackstopOrderingAndRejectsInvalidPeers(t *testing.T) {
	for _, id := range []string{"a", "m", "z"} {
		checkBackstopOrdering(t, id)
	}
	p := ownedRenderProfile("vllm", "m", &control.OwnedLaunch{Port: 9100, ModelPath: "/models/m"})
	for _, peers := range []string{"foreign.service", p.Unit, "lws-owned-z.service lws-owned-a.service", "lws-owned-a.service lws-owned-a.service", "lws-owned-a.service\nAfter=external.service", "lws-owned-%n.service", "lws-owned-a.service  lws-owned-z.service", strings.Repeat("lws-owned-a.service ", 33)} {
		p.NativeModel.Owned.Conflicts = peers
		if _, err := RenderOwnedUnit(p); err == nil {
			t.Fatal("unsafe peers rendered", peers)
		}
	}
}

func checkBackstopOrdering(t *testing.T, id string) {
	t.Helper()
	p := ownedRenderProfile("vllm", id, &control.OwnedLaunch{Port: 9100, ModelPath: "/models/m"})
	peers := []string{}
	for _, other := range []string{"a", "m", "z"} {
		if other != id {
			peers = append(peers, "lws-owned-"+other+".service")
		}
	}
	p.NativeModel.Owned.Conflicts = strings.Join(peers, " ")
	raw, err := RenderOwnedUnit(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if after, ok := strings.CutPrefix(line, "After="); ok {
			for _, peer := range strings.Fields(after) {
				if peer >= p.Unit {
					t.Fatal("ordering cycle possible", p.Unit, peer)
				}
			}
		}
	}
}
