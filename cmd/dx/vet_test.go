package main

import "testing"

func TestVetInstallTargetMapsSemverAndPseudoVersions(t *testing.T) {
	cases := map[string]string{
		"v1.0.0":                              "github.com/datakaveri/dx-common-go/vet/cmd/dxvet@v1.0.0",
		"v1.2.3-rc.1":                         "github.com/datakaveri/dx-common-go/vet/cmd/dxvet@v1.2.3-rc.1",
		"v0.0.0-20261223070000-af7092488123":  "github.com/datakaveri/dx-common-go/vet/cmd/dxvet@af7092488123",
		"v0.7.1-0.20261223070000-af7092488123": "github.com/datakaveri/dx-common-go/vet/cmd/dxvet@af7092488123",
		"":                                    "github.com/datakaveri/dx-common-go/vet/cmd/dxvet@latest",
		"(devel)":                             "github.com/datakaveri/dx-common-go/vet/cmd/dxvet@latest",
	}
	for in, want := range cases {
		if got := vetInstallTarget(in); got != want {
			t.Errorf("vetInstallTarget(%q) = %q, want %q", in, got, want)
		}
	}
}
