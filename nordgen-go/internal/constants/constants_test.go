package constants

import (
	"slices"
	"strings"
	"testing"
)

func TestGroupMappings(t *testing.T) {
	tests := map[string]string{
		"standard":  GroupStandardID,
		"p2p":       GroupP2PID,
		"dedicated": GroupDedicatedID,
		"onion":     GroupOnionID,
		"double":    GroupDoubleID,
	}
	for alias, identifier := range tests {
		if GroupMask(identifier) == 0 {
			t.Errorf("GroupMask(%q) = false", identifier)
		}
		actualIdentifier, exists := GroupID(alias)
		if !exists || actualIdentifier != identifier {
			t.Errorf("GroupID(%q) = %q, %v", alias, actualIdentifier, exists)
		}
		actualAlias := GroupMask(identifier).Combination()
		if actualAlias != alias {
			t.Errorf("Combination(%q) = %q", identifier, actualAlias)
		}
	}
	if GroupMask("unknown") != 0 {
		t.Fatal("GroupMask accepted unknown identifier")
	}
	if _, exists := GroupID("unknown"); exists {
		t.Fatal("GroupID accepted unknown alias")
	}
	if GroupMask("unknown").Combination() != "" {
		t.Fatal("Combination accepted unknown identifier")
	}
}

func BenchmarkGroupLookups(b *testing.B) {
	ids := []string{GroupStandardID, GroupP2PID, GroupDedicatedID, GroupOnionID, GroupDoubleID, "legacy_unknown"}
	for b.Loop() {
		for _, id := range ids {
			if group := GroupMask(id); group != 0 {
				GroupID(group.Combination())
			}
		}
	}
}

func TestGroupCombinations(t *testing.T) {
	for subset := range GroupSetCount {
		var ids []string
		names := make(map[string]string)
		var set GroupSet
		for i, group := range groups {
			if subset&(1<<i) != 0 {
				ids = append(ids, group.identifier)
				names[group.identifier] = group.alias
				set |= GroupMask(group.identifier)
			}
		}
		slices.Sort(ids)
		for i, id := range ids {
			ids[i] = names[id]
		}
		if got, want := set.Combination(), strings.Join(ids, "_"); got != want {
			t.Fatalf("combination %d = %q, want %q", subset, got, want)
		}
	}
}
