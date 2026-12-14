// Package openapi checks requests against a service's OpenAPI document and
// serves that document.
//
// A service loads its document once (Load or LoadFile) and hands it to the
// router with its options, RouterSpec{OpenAPI: doc.Mount(opts)}. The router
// then
//
//   - serves the document at RouterSpec.DocsPath: /openapi.json, and the
//     Swagger UI page when Options.SwaggerUI is set;
//   - checks each request against it when Options.ValidateRequests is set,
//     and answers a request that does not match with a 400 through the
//     router's normal error path (so a service's ProblemWriter or response
//     style shapes it like every other error);
//   - checks JSON responses when Options.ValidateResponses is set (a
//     development and CI gate: a non-matching response becomes a 500).
//
// A failed check reaches the service as a Failure: where the request failed
// (a parameter or the body), what kind of failure it was, and for a broken
// rule which rule and where. Options.Detail turns it into the 400's detail
// text, for a service that must word it as the system it replaces did. The
// library that does the checking is not part of this API: swapping it
// changes nothing for a service.
//
// A Failure never carries a value from the request body (a body may hold a
// password); the only request text it carries is the raw value of a
// parameter that could not be read as its declared type.
package openapi
