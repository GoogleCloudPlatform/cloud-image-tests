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
	"github.com/google/go-cmp/cmp"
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
		{name: "debian", img: &compute.Image{Name: "debian-13-trixie-v20261201"}, want: true},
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

func TestBuildInstanceMetadata(t *testing.T) {
	tests := []struct {
		name       string
		pkg        string
		ver        string
		failOnWarn bool
		want       map[string]string
	}{
		{
			name: "default_flags",
			want: map[string]string{
				imagetest.ShouldRebootDuringTest: "true",
			},
		},
		{
			name:       "all_flags_set",
			pkg:        "google-guest-agent",
			ver:        "1:20261115.00-g1",
			failOnWarn: true,
			want: map[string]string{
				imagetest.ShouldRebootDuringTest: "true",
				metaPackageKey:                   "google-guest-agent",
				metaTargetVersionKey:             "1:20261115.00-g1",
				metaFailOnWarningsKey:            "true",
			},
		},
		{
			name: "package_only",
			pkg:  "google-guest-agent",
			want: map[string]string{
				imagetest.ShouldRebootDuringTest: "true",
				metaPackageKey:                   "google-guest-agent",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := buildInstanceMetadata(tc.pkg, tc.ver, tc.failOnWarn)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("buildInstanceMetadata(%q, %q, %t) mismatch (-want +got):\n%s", tc.pkg, tc.ver, tc.failOnWarn, diff)
			}
		})
	}
}

func TestSetupDefaultFlags(t *testing.T) {
	origPkg, origVer, origWarn := *targetPackage, *targetVersion, *failOnWarnings
	t.Cleanup(func() {
		*targetPackage, *targetVersion, *failOnWarnings = origPkg, origVer, origWarn
	})
	*targetPackage = ""
	*targetVersion = ""
	*failOnWarnings = false

	twf := newTestWorkflow(t, &compute.Image{Name: "debian-13-trixie-v20261201", Architecture: "X86_64"})
	if err := TestSetup(twf); err != nil {
		t.Fatalf("TestSetup(debian-13, default flags) returned error: %v", err)
	}
	if msg := twf.SkippedMessage(); msg != "" {
		t.Errorf("TestSetup(debian-13, default flags) unexpectedly skipped: %q", msg)
	}
}

func TestSetupSupportedImages(t *testing.T) {
	origPkg, origVer, origWarn := *targetPackage, *targetVersion, *failOnWarnings
	t.Cleanup(func() {
		*targetPackage, *targetVersion, *failOnWarnings = origPkg, origVer, origWarn
	})

	tests := []struct {
		name string
		img  *compute.Image
		pkg  string
		ver  string
	}{
		{
			name: "debian_13",
			img:  &compute.Image{Name: "debian-13-trixie-v20261201", Architecture: "X86_64"},
			pkg:  "google-guest-agent",
			ver:  "1:20261115.00-g1",
		},
		{
			name: "windows_server_2022",
			img: &compute.Image{
				Name:            "windows-server-2022-dc-v20261201",
				Architecture:    "X86_64",
				GuestOsFeatures: []*compute.GuestOsFeature{{Type: "WINDOWS"}},
			},
			pkg: "google-compute-engine-windows",
			ver: "20261115.00.0@1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			*targetPackage = tc.pkg
			*targetVersion = tc.ver
			*failOnWarnings = true
			twf := newTestWorkflow(t, tc.img)
			if err := TestSetup(twf); err != nil {
				t.Fatalf("TestSetup(%q) returned error: %v", tc.img.Name, err)
			}
			if msg := twf.SkippedMessage(); msg != "" {
				t.Errorf("TestSetup(%q) unexpectedly skipped: %q", tc.img.Name, msg)
			}
		})
	}
}

func TestSetupSkipsUnsupportedImage(t *testing.T) {
	twf := newTestWorkflow(t, &compute.Image{Name: "ubuntu-2404-noble-amd64-v20261201", Architecture: "X86_64"})
	if err := TestSetup(twf); err != nil {
		t.Fatalf("TestSetup(ubuntu-2404) returned error: %v", err)
	}
	if twf.SkippedMessage() == "" {
		t.Errorf("TestSetup(ubuntu-2404) did not call t.Skip on unsupported image")
	}
}

func TestSetupRejectsInvalidFlags(t *testing.T) {
	origPkg, origVer := *targetPackage, *targetVersion
	t.Cleanup(func() {
		*targetPackage, *targetVersion = origPkg, origVer
	})
	twf := newTestWorkflow(t, &compute.Image{Name: "debian-13-trixie-v20261201", Architecture: "X86_64"})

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
