// Package policy is the message contract for changing one relationship in
// dx-authz-go: which subject gets, or loses, which relation on which resource.
//
// dx-acl-go and dx-catalogue-go put a Request in the body of the policy
// messages they publish on RabbitMQ (routing keys policy.create and
// policy.delete); dx-authz-go reads it and writes or deletes the matching
// relationship in its store. The JSON field names below are that wire
// contract. They are the ones the services exchange today, byte for byte: the
// test auth/fga/parity_test.go pins them to the legacy auth/fga types this
// package replaces.
//
// The package holds the types only. Publishing and consuming the messages stay
// with the services, each in its own message envelope.
package policy

// SubjectType says what kind of subject a relationship is about.
type SubjectType string

const (
	// SubjectTypeUser is a person, identified by their user ID.
	SubjectTypeUser SubjectType = "user"
	// SubjectTypeGroup is a group of users. Group IDs are unique only inside
	// their organisation, so a Request about a group must set OrganisationID.
	SubjectTypeGroup SubjectType = "group"
	// SubjectTypeAgent is an AI agent acting under a delegation grant. Agents
	// only ever hold delegated_* relations, never a user's own relations.
	SubjectTypeAgent SubjectType = "agent"
)

// Request names one relationship: the subject (SubjectType, SubjectID) has
// Relation on the resource (ResourceType, ResourceID). Whether the message
// grants or revokes it is said by the message it travels in (its routing key
// and action), not by the Request.
//
// The validate tags are for services that check a Request with a struct
// validator before publishing or after receiving it; the JSON does not depend
// on them.
type Request struct {
	SubjectType SubjectType `json:"subject_type" validate:"required,oneof=user group agent"`
	SubjectID   string      `json:"subject_id" validate:"required"`
	// OrganisationID scopes a group subject (see SubjectTypeGroup). It is
	// left out of the JSON when empty, as for any other subject.
	OrganisationID string `json:"organisation_id,omitempty"`
	ResourceType   string `json:"resource_type" validate:"required"`
	ResourceID     string `json:"resource_id" validate:"required"`
	Relation       string `json:"relation" validate:"required"`
}
