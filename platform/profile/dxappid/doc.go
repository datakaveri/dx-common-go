// Package dxappid lets a DX service accept application credentials and
// user-to-user delegations: the client for the AppIdVerificationService
// (VerifyAppId, ResolveDelegation, CheckItemAccess, GetItem), the HTTP
// middleware that turns a Basic appId:appSecret or a `did` header into the
// caller's identity, and the Keycloak token source those calls use.
//
// It is part of the DX profile, not of the core: application credentials,
// delegations and the AppIdVerificationService are DX's, and the 401 and
// 403 bodies the middleware writes are the DX error bodies services already
// return. A service outside DX has no use for it.
//
// This package was auth/appid; that path forwards here until roadmap Phase 6.
package dxappid
