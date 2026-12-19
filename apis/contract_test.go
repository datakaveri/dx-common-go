package apis_test

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	aclv1 "github.com/datakaveri/dx-common-go/apis/acl/v1"
	"github.com/datakaveri/dx-common-go/apis/appidpb"
	cataloguev1 "github.com/datakaveri/dx-common-go/apis/catalogue/v1"
	"github.com/datakaveri/dx-common-go/apis/cataloguepb"
	"github.com/datakaveri/dx-common-go/apis/creditspb"
	userv1 "github.com/datakaveri/dx-common-go/apis/user/v1"
	"github.com/datakaveri/dx-common-go/apis/userpb"
)

// TestContractIdentity pins what both servers (Java controlplane and the Go
// service) and every caller depend on: service names, RPC names and the Java
// generation options. A change here is a change to a contract two languages
// implement, so it must be deliberate and copied to the Java dx-common too.
func TestContractIdentity(t *testing.T) {
	cases := []struct {
		file        protoreflect.FileDescriptor
		service     protoreflect.FullName
		rpcs        []string
		javaPackage string
	}{
		{cataloguev1.File_dx_apis_catalogue_v1_item_proto,
			"dx.apis.catalogue.v1.ItemService", []string{"GetItem"},
			"org.cdpg.dx.apis.catalogue.v1"},
		{userv1.File_dx_apis_user_v1_user_proto,
			"dx.apis.user.v1.UserService", []string{"GetUser", "GrantRoles", "RevokeRoles"},
			"org.cdpg.dx.apis.user.v1"},
		{aclv1.File_dx_apis_acl_v1_policy_proto,
			"dx.apis.acl.v1.PolicyService", []string{"ListActivePolicies", "CreatePolicy"},
			"org.cdpg.dx.apis.acl.v1"},
		{aclv1.File_dx_apis_acl_v1_access_request_proto,
			"dx.apis.acl.v1.AccessRequestService", []string{"ListAccessRequests"},
			"org.cdpg.dx.apis.acl.v1"},
	}
	for _, c := range cases {
		t.Run(string(c.service), func(t *testing.T) {
			svcs := c.file.Services()
			if svcs.Len() != 1 || svcs.Get(0).FullName() != c.service {
				t.Fatalf("want exactly service %s in %s", c.service, c.file.Path())
			}
			var got []string
			for i := 0; i < svcs.Get(0).Methods().Len(); i++ {
				got = append(got, string(svcs.Get(0).Methods().Get(i).Name()))
			}
			if !slices.Equal(got, c.rpcs) {
				t.Errorf("rpcs = %v, want %v", got, c.rpcs)
			}
			opts, _ := c.file.Options().(*descriptorpb.FileOptions)
			if opts.GetJavaPackage() != c.javaPackage || !opts.GetJavaMultipleFiles() {
				t.Errorf("java options = (%q, multiple=%v), want (%q, true)",
					opts.GetJavaPackage(), opts.GetJavaMultipleFiles(), c.javaPackage)
			}
		})
	}
}

// TestMovedContractsIdentity pins the exact protobuf service and RPC names of
// the four gRPC packages moved unchanged from grpc/*pb in Phase 6 so their
// wire contracts stay byte-for-byte identical across all Go and Java callers.
func TestMovedContractsIdentity(t *testing.T) {
	cases := []struct {
		file    protoreflect.FileDescriptor
		service protoreflect.FullName
		rpcs    []string
	}{
		{appidpb.File_appid_verification_proto,
			"org.cdpg.dx.auth.appid.v1.AppIdVerificationService",
			[]string{"VerifyAppId", "CheckItemAccess", "ResolveDelegation", "GetItem"}},
		{cataloguepb.File_dx_catalogue_v1_catalogue_proto,
			"dx.catalogue.v1.CatalogueService",
			[]string{"GetItem", "GetItemAccessInfo", "GetItemWithAccess", "TransferOwnership", "CountUse"}},
		{creditspb.File_dx_credits_v1_credits_proto,
			"dx.credits.v1.CreditsService",
			[]string{"EnsureAccount", "DeleteUserRequests"}},
		{userpb.File_dx_user_v1_delegation_proto,
			"dx.user.v1.DelegationService",
			[]string{"CheckItemAccess"}},
		{userpb.File_dx_user_v1_organisation_proto,
			"dx.user.v1.OrganisationService",
			[]string{"GetOrgAdmin", "GetDepartments"}},
		{userpb.File_dx_user_v1_roles_proto,
			"dx.user.v1.RoleService",
			[]string{"GrantRoles", "RevokeRoles"}},
		{userpb.File_dx_user_v1_sharing_proto,
			"dx.user.v1.SharingService",
			[]string{"ListSharedItems"}},
	}
	for _, c := range cases {
		t.Run(string(c.service), func(t *testing.T) {
			svcs := c.file.Services()
			if svcs.Len() != 1 || svcs.Get(0).FullName() != c.service {
				t.Fatalf("want exactly service %s in %s", c.service, c.file.Path())
			}
			var got []string
			for i := 0; i < svcs.Get(0).Methods().Len(); i++ {
				got = append(got, string(svcs.Get(0).Methods().Get(i).Name()))
			}
			if !slices.Equal(got, c.rpcs) {
				t.Errorf("rpcs = %v, want %v", got, c.rpcs)
			}
		})
	}
}
