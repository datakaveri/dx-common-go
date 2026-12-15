// Package check is dx-authz-go's relationship check, POST /v1/check: "does
// this subject have this relation on this resource?"
//
// It has two parts:
//
//   - The contract, Request and Response: the JSON both sides of /v1/check
//     exchange. dx-authz-go serves the endpoint with these types, and callers
//     send and read them. They are not deprecated: the endpoint is live.
//   - The client, Client: how a caller asks. It is deprecated. The standard way
//     to ask dx-authz-go for a decision is platform/authz/client, which speaks
//     the AuthZEN contract (POST /access/v1/evaluation) and names permissions
//     instead of hand-written relation names.
//
// Why a deprecated client has a platform home at all: dx-gateway-go still
// makes its real decisions through /v1/check (its AUTHZEN_MODE is legacy by
// default, and shadow only compares AuthZEN beside it), and three services keep
// it behind authz.mode=legacy. The client moved here unchanged so the legacy
// tree (auth/fga) can be deleted without waiting for those switches; it goes
// when the last caller has moved to AuthZEN.
//
// A subject's kind is a policy.SubjectType, the same kinds that policy
// messages grant relations to.
package check
