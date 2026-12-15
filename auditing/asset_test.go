package auditing

import (
	"testing"

	"github.com/datakaveri/dx-common-go/auth"
)

func TestSetAsset(t *testing.T) {
	const org, owner = "a755b8b9-3f45-4d6e-bf25-ec92eb3ccfd6", "67ffdf06-a5ab-4dd3-a429-78308da740ef"
	r := &Record{AssetID: "x", AssetType: "adex:DataBank"}
	r.SetAsset(map[string]any{
		"name": "Crops", "shortDescription": "short", "type": []any{"iudx:Resource", "adex:AiModel"}, "accessPolicy": "RESTRICTED",
		"organizationId": org, "organization": "Org", "organizationType": "Public", "ownerUserId": owner, "ownerUserName": "Ada",
	})
	want := Record{AssetID: "x", AssetName: "Crops", AssetShortDescription: "short", AssetType: "AI_MODEL", AssetAccessPolicy: "RESTRICTED",
		AssetOrgID: org, AssetOrgName: "Org", AssetOrgType: "Public", AssetProviderID: owner, AssetProviderName: "Ada"}
	if r.AssetName != want.AssetName || r.AssetShortDescription != want.AssetShortDescription || r.AssetType != want.AssetType ||
		r.AssetAccessPolicy != want.AssetAccessPolicy || r.AssetOrgID != want.AssetOrgID || r.AssetOrgName != want.AssetOrgName ||
		r.AssetOrgType != want.AssetOrgType || r.AssetProviderID != want.AssetProviderID || r.AssetProviderName != want.AssetProviderName || r.AssetID != "x" {
		t.Errorf("got %+v", r)
	}
	// Absent, wrongly typed or malformed values change nothing.
	r.SetAsset(map[string]any{"name": 5, "type": []any{"iudx:COS"}, "organizationId": "not-a-uuid", "ownerUserId": nil})
	if r.AssetName != "Crops" || r.AssetType != "AI_MODEL" || r.AssetOrgID != org || r.AssetProviderID != owner {
		t.Errorf("overwritten: %+v", r)
	}
	(*Record)(nil).SetAsset(nil)
}

func TestAssetType(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want string
	}{
		{[]any{"adex:DataBank"}, "DATABANK"}, {[]string{"iudx:AI-Model"}, "AI_MODEL"}, {"Apps", "USECASE"},
		{[]any{"ai_model"}, "AI_MODEL"}, {[]any{"iudx:Owner", 3}, ""}, {nil, ""},
	} {
		if got := assetType(tc.in); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRecordCarriesTheIssuer(t *testing.T) {
	if r := BaseRecord(auth.DxUser{ID: "u", Issuer: "https://kc/realm"}, OriginAAA, "/", "GET", "", "", ""); r.Issuer != "https://kc/realm" {
		t.Errorf("issuer %q", r.Issuer)
	}
}
