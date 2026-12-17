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
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestValidateInputs(t *testing.T) {
	for _, good := range []string{"google-guest-agent", "google-compute-engine-windows", "g++_1.0"} {
		if err := validatePackageName(good); err != nil {
			t.Errorf("validatePackageName(%q) unexpected error: %v", good, err)
		}
	}
	for _, bad := range []string{"", "-y", "--allow-unauthenticated", "pkg;rm -rf /", "pkg name", "../etc"} {
		if err := validatePackageName(bad); err == nil {
			t.Errorf("validatePackageName(%q) = nil, want error", bad)
		}
	}
	for _, good := range []string{"1:20261203.01-g1", "20261203.01-g1.el9", "20261203.01^post1-g1.el9", "20261203.01.0@1", "1.0~rc1+git2"} {
		if err := validateVersion(good); err != nil {
			t.Errorf("validateVersion(%q) unexpected error: %v", good, err)
		}
	}
	for _, bad := range []string{"", "-1.0", "1.0;id", "1.0 2.0", "1.0/../../x"} {
		if err := validateVersion(bad); err == nil {
			t.Errorf("validateVersion(%q) = nil, want error", bad)
		}
	}
}

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "state.json")
	want := &downgradeState{
		Phase:           phaseDowngraded,
		PackageName:     defaultLinuxPackage,
		Arch:            "amd64",
		PackageManager:  "apt",
		OriginalVersion: "1:20261203.01-g1",
		TargetVersion:   "1:20261115.00-g1",
		BootID:          "boot-1",
	}
	if err := writeStateAtomic(path, want); err != nil {
		t.Fatalf("writeStateAtomic failed: %v", err)
	}
	got, err := readState(path)
	if err != nil {
		t.Fatalf("readState failed: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("state mismatch (-want +got):\n%s", diff)
	}
}
