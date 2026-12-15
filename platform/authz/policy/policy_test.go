package policy_test

import (
	"encoding/json"
	"testing"

	"github.com/datakaveri/dx-common-go/platform/authz/policy"
)

// TestRequestJSON pins the message body dx-authz-go reads: the field names,
// their order, and OrganisationID left out when empty.
func TestRequestJSON(t *testing.T) {
	for name, tc := range map[string]struct {
		req  policy.Request
		want string
	}{
		"user": {
			policy.Request{SubjectType: policy.SubjectTypeUser, SubjectID: "u1",
				ResourceType: "resource", ResourceID: "r1", Relation: "consumer"},
			`{"subject_type":"user","subject_id":"u1","resource_type":"resource","resource_id":"r1","relation":"consumer"}`,
		},
		"group in an organisation": {
			policy.Request{SubjectType: policy.SubjectTypeGroup, SubjectID: "g1", OrganisationID: "o1",
				ResourceType: "resource", ResourceID: "r1", Relation: "consumer"},
			`{"subject_type":"group","subject_id":"g1","organisation_id":"o1","resource_type":"resource","resource_id":"r1","relation":"consumer"}`,
		},
	} {
		got, err := json.Marshal(tc.req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(got) != tc.want {
			t.Errorf("%s\n got %s\nwant %s", name, got, tc.want)
		}
		var back policy.Request
		if err := json.Unmarshal(got, &back); err != nil || back != tc.req {
			t.Errorf("%s: round trip gave %+v (err %v)", name, back, err)
		}
	}
}
