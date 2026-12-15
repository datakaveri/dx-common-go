package check

import "github.com/datakaveri/dx-common-go/platform/authz/policy"

// Request asks whether a subject has a relation on a resource.
//
// For a group subject, OrganisationID must be set: group IDs are unique only
// inside their organisation (see policy.SubjectTypeGroup).
type Request struct {
	SubjectType    policy.SubjectType `json:"subject_type" validate:"required,oneof=user group agent"`
	SubjectID      string             `json:"subject_id" validate:"required"`
	OrganisationID string             `json:"organisation_id,omitempty"`
	ResourceType   string             `json:"resource_type" validate:"required"`
	ResourceID     string             `json:"resource_id" validate:"required"`
	Relation       string             `json:"relation" validate:"required"`

	// The end user's realm roles, organisation and delegator (the token's
	// "did" claim). dx-authz-go decides a user's read of a catalogue
	// resource the way the Java platform did (owner, cos_admin, org_admin,
	// access rules), so a caller that holds the user's token sends them.
	// Optional: a relationship check that does not need them ignores them.
	SubjectRoles          []string `json:"subject_roles,omitempty"`
	SubjectOrganisationID string   `json:"subject_organisation_id,omitempty"`
	DelegatorID           string   `json:"delegator_id,omitempty"`
}

// Response is dx-authz-go's decision. Subject, Object and Relation echo what
// was checked, in the store's own notation ("user:u1", "resource:r1").
type Response struct {
	Allowed  bool   `json:"allowed"`
	Subject  string `json:"subject"`
	Object   string `json:"object"`
	Relation string `json:"relation"`
}
