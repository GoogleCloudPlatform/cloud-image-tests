// Copyright 2026 Google LLC.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package packagedowngrade

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/GoogleCloudPlatform/cloud-image-tests"
	daisycompute "github.com/GoogleCloudPlatform/compute-daisy/compute"
	"google.golang.org/api/compute/v1"
)

func newTestWorkflow(t *testing.T, img *compute.Image) *imagetest.TestWorkflow {
	t.Helper()
	imgJSON, err := json.Marshal(img)
	if err != nil {
		t.Fatalf("json.Marshal(img) failed: %v", err)
	}
	srv, client, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.String() {
		case "/projects/fake-project?alt=json&prettyPrint=false":
			fmt.Fprint(w, `{"Name":"fake-project"}`)
		case "/projects/fake-project/zones/us-central1-a?alt=json&prettyPrint=false":
			fmt.Fprint(w, `{"Name":"us-central1-a"}`)
		case "/projects/fake-project/zones/us-central1-a/machineTypes/n2-standard-2?alt=json&prettyPrint=false":
			fmt.Fprint(w, `{"Name":"n2-standard-2"}`)
		case fmt.Sprintf("/projects/fake-cloud/global/images/%s?alt=json&prettyPrint=false", img.Name):
			w.Write(imgJSON)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintln(w, "unexpected request:", r.Method, r.URL)
		}
	}))
	if err != nil {
		t.Fatalf("daisycompute.NewTestClient failed: %v", err)
	}
	t.Cleanup(srv.Close)
	twf, err := imagetest.NewTestWorkflow(&imagetest.TestWorkflowOpts{
		Client:   client,
		Name:     Name,
		Image:    "projects/fake-cloud/global/images/" + img.Name,
		Timeout:  "20m",
		Project:  "fake-project",
		Zone:     "us-central1-a",
		X86Shape: "n2-standard-2",
	}, nil)
	if err != nil {
		t.Fatalf("imagetest.NewTestWorkflow failed: %v", err)
	}
	return twf
}

func TestIsSupportedImage(t *testing.T) {
	tests := []struct {
		name string
		img  *compute.Image
		want bool
	}{
		{name: "debian", img: &compute.Image{Name: "debian-12-bookworm-v20261201"}, want: true},
		{name: "rhel", img: &compute.Image{Name: "rhel-9-v20261201"}, want: true},
		{name: "centos", img: &compute.Image{Name: "centos-stream-9-v20261201"}, want: true},
		{name: "rocky", img: &compute.Image{Name: "rocky-linux-9-v20261201"}, want: true},
		{name: "almalinux", img: &compute.Image{Name: "almalinux-9-v20261201"}, want: true},
		{name: "oracle", img: &compute.Image{Name: "oracle-linux-9-v20261201"}, want: true},
		{
			name: "windows_64",
			img: &compute.Image{
				Name:            "windows-server-2022-dc-v20261201",
				GuestOsFeatures: []*compute.GuestOsFeature{{Type: "WINDOWS"}},
			},
			want: true,
		},
		{
			name: "windows_32_skipped",
			img: &compute.Image{
				Name:            "windows-10-enterprise-x86-v20261201",
				GuestOsFeatures: []*compute.GuestOsFeature{{Type: "WINDOWS"}},
			},
			want: false,
		},
		{name: "ubuntu_skipped", img: &compute.Image{Name: "ubuntu-2404-noble-amd64-v20261201"}, want: false},
		{name: "sles_skipped", img: &compute.Image{Name: "sles-15-sp6-v20261201"}, want: false},
		{name: "cos_skipped", img: &compute.Image{Name: "cos-stable-v20261201"}, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSupportedImage(tc.img); got != tc.want {
				t.Errorf("isSupportedImage(%q) = %t, want %t", tc.img.Name, got, tc.want)
			}
		})
	}
}

func TestSetupSupportedAndSkippedImages(t *testing.T) {
	origPkg, origVer, origWarn := *targetPackage, *targetVersion, *failOnWarnings
	t.Cleanup(func() {
		*targetPackage, *targetVersion, *failOnWarnings = origPkg, origVer, origWarn
	})
	*targetPackage = "google-guest-agent"
	*targetVersion = "1:20261115.00-g1"
	*failOnWarnings = true

	twf := newTestWorkflow(t, &compute.Image{Name: "debian-12-bookworm-v20261201", Architecture: "X86_64"})
	if err := TestSetup(twf); err != nil {
		t.Fatalf("TestSetup(debian-12) returned error: %v", err)
	}
	if msg := twf.SkippedMessage(); msg != "" {
		t.Errorf("TestSetup(debian-12) unexpectedly skipped: %q", msg)
	}

	winWF := newTestWorkflow(t, &compute.Image{
		Name:            "windows-server-2022-dc-v20261201",
		Architecture:    "X86_64",
		GuestOsFeatures: []*compute.GuestOsFeature{{Type: "WINDOWS"}},
	})
	if err := TestSetup(winWF); err != nil {
		t.Fatalf("TestSetup(windows-server-2022) returned error: %v", err)
	}
	if msg := winWF.SkippedMessage(); msg != "" {
		t.Errorf("TestSetup(windows-server-2022) unexpectedly skipped: %q", msg)
	}

	skippedWF := newTestWorkflow(t, &compute.Image{Name: "ubuntu-2404-noble-amd64-v20261201", Architecture: "X86_64"})
	if err := TestSetup(skippedWF); err != nil {
		t.Fatalf("TestSetup(ubuntu-2404) returned error: %v", err)
	}
	if skippedWF.SkippedMessage() == "" {
		t.Errorf("TestSetup(ubuntu-2404) did not call t.Skip on unsupported image")
	}
}

func TestSetupRejectsInvalidFlags(t *testing.T) {
	origPkg, origVer := *targetPackage, *targetVersion
	t.Cleanup(func() {
		*targetPackage, *targetVersion = origPkg, origVer
	})
	twf := newTestWorkflow(t, &compute.Image{Name: "debian-12-bookworm-v20261201", Architecture: "X86_64"})

	*targetPackage = "--malicious"
	if err := TestSetup(twf); err == nil {
		t.Errorf("TestSetup accepted invalid package flag %q", *targetPackage)
	}
	*targetPackage = ""
	*targetVersion = "1.0;id"
	if err := TestSetup(twf); err == nil {
		t.Errorf("TestSetup accepted invalid version flag %q", *targetVersion)
	}
}
