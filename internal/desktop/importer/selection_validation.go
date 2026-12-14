package importer

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"whaleisle/internal/store/storelocale"
)

var skillTargetGOOS = runtime.GOOS

func skillTargetKey(label string) string {
	return skillTargetKeyForOS(label, skillTargetGOOS)
}

func skillTargetKeyForOS(label, goos string) string {
	if goos == "windows" {
		return strings.ToLower(label)
	}
	return label
}

func selectedSkillTargetSet(items []CatalogItem) map[string]struct{} {
	targets := make(map[string]struct{}, len(items))
	for _, it := range items {
		if !it.Selected {
			continue
		}
		targets[skillTargetKey(it.Label)] = struct{}{}
	}
	return targets
}

// Match Electron's admission rule: distinct selected skill sources must not
// silently overwrite one shared destination, even when Overwrite is enabled.
func validateSelectedSkills(cat Catalog, sel ApplySelection) error {
	rows := make(map[string]CatalogItem, len(cat.Skills))
	for _, row := range cat.Skills {
		rows[row.ID] = row
	}
	selected := map[string]string{}
	for _, id := range sel.SelectedSkillIDs {
		row, ok := rows[id]
		if !ok {
			continue
		}
		target := skillTargetKey(row.Label)
		if previous, ok := selected[target]; ok && previous != id {
			return errors.New(fmt.Sprintf(storelocale.T(storelocale.KeyStoreImporterSelectedSkillsSAndSTargetTheSameDest), previous, id, row.Label))
		}
		selected[target] = id
	}
	return nil
}
