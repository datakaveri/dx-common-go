package auditing

import (
	"strings"

	"github.com/google/uuid"
)

// assetTypes are the platform's item types as asset_type stores them, by the
// item document's type without prefix, '-' and '_', upper-cased.
var assetTypes = map[string]string{
	"DATABANK": "DATABANK",
	"AIMODEL":  "AI_MODEL",
	"APPS":     "USECASE",
}

// SetAsset fills every asset field but the id from item, a catalogue item
// document. A field the document lacks is left as it is. Safe on nil.
func (r *Record) SetAsset(item map[string]any) {
	if r == nil {
		return
	}
	set := func(dst *string, field string) {
		if v, _ := item[field].(string); v != "" {
			*dst = v
		}
	}
	// The consumer stores these two as UUIDs; a malformed one would lose the row.
	setID := func(dst *string, field string) {
		if v, _ := item[field].(string); uuid.Validate(v) == nil {
			*dst = v
		}
	}
	set(&r.AssetName, "name")
	set(&r.AssetShortDescription, "shortDescription")
	if t := assetType(item["type"]); t != "" {
		r.AssetType = t
	}
	set(&r.AssetAccessPolicy, "accessPolicy")
	setID(&r.AssetOrgID, "organizationId")
	set(&r.AssetOrgName, "organization")
	set(&r.AssetOrgType, "organizationType")
	setID(&r.AssetProviderID, "ownerUserId")
	set(&r.AssetProviderName, "ownerUserName")
}

// assetType is the first platform type in an item's type list, "" when there
// is none.
func assetType(v any) string {
	var types []string
	switch t := v.(type) {
	case string:
		types = []string{t}
	case []string:
		types = t
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok {
				types = append(types, s)
			}
		}
	}
	for _, t := range types {
		if _, after, ok := strings.Cut(t, ":"); ok {
			t = after
		}
		t = strings.ToUpper(strings.NewReplacer("-", "", "_", "").Replace(t))
		if known, ok := assetTypes[t]; ok {
			return known
		}
	}
	return ""
}
