package pages

import (
	"slices"
	"testing"
)

func TestLibraryHardwareBadgesNameEachMissingAssetWithItsTab(t *testing.T) {
	keys := func(badges []hardwareBadge) []string {
		out := make([]string, 0, len(badges))
		for _, b := range badges {
			out = append(out, b.key)
		}
		return out
	}
	empty := libraryHardwareBadges(false, true, taskAssets{})
	if got := keys(empty); !slices.Equal(got, []string{"library.hw.missing_engine", "library.hw.missing_model"}) {
		t.Fatalf("empty node badges = %v", got)
	}
	if empty[0].tab != libraryTabEngines || empty[1].tab != libraryTabModels || empty[0].kind != stateWarning {
		t.Fatalf("missing badges jump to wrong tabs: %+v", empty)
	}
	if got := keys(libraryHardwareBadges(false, true, taskAssets{engine: true})); !slices.Equal(got, []string{"library.hw.missing_model"}) {
		t.Fatalf("engine-only badges = %v", got)
	}
	ready := libraryHardwareBadges(false, true, taskAssets{engine: true, model: true})
	if len(ready) != 1 || ready[0].key != "library.hw.ready" || ready[0].action != "" || ready[0].kind != stateSuccess {
		t.Fatalf("ready badges = %+v", ready)
	}
	if got := libraryHardwareBadges(false, false, taskAssets{}); len(got) != 0 {
		t.Fatalf("unscanned node must not claim missing assets: %+v", got)
	}
	if got := keys(libraryHardwareBadges(true, true, taskAssets{})); !slices.Equal(got, []string{"nodes.lib.hw_cached"}) {
		t.Fatalf("offline badges = %v", got)
	}
}
