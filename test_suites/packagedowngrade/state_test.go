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

func TestValidatePackageName(t *testing.T) {
	tests := []struct {
		name    string
		pm      string
		pkg     string
		wantErr bool
	}{
		{name: "apt_valid", pm: pkgManagerAPT, pkg: "google-guest-agent"},
		{name: "apt_valid_plus_dot", pm: pkgManagerAPT, pkg: "g++-12.2"},
		{name: "apt_trailing_dash", pm: pkgManagerAPT, pkg: "google-guest-agent-", wantErr: true},
		{name: "apt_underscore", pm: pkgManagerAPT, pkg: "google_guest_agent", wantErr: true},
		{name: "apt_leading_dash", pm: pkgManagerAPT, pkg: "--allow-unauthenticated", wantErr: true},
		{name: "dnf_valid", pm: pkgManagerDNF, pkg: "google-guest-agent"},
		{name: "dnf_valid_underscore", pm: pkgManagerDNF, pkg: "g++_1.0"},
		{name: "dnf_local_rpm_suffix", pm: pkgManagerDNF, pkg: "google-guest-agent.rpm", wantErr: true},
		{name: "dnf_local_rpm_upper", pm: pkgManagerDNF, pkg: "google-guest-agent.RPM", wantErr: true},
		{name: "dnf_trailing_dash", pm: pkgManagerDNF, pkg: "google-guest-agent-", wantErr: true},
		{name: "googet_valid", pm: pkgManagerGooGet, pkg: "google-compute-engine-windows"},
		{name: "googet_dot_arch_injection", pm: pkgManagerGooGet, pkg: "pkg.x86_64", wantErr: true},
		{name: "googet_local_goo_suffix", pm: pkgManagerGooGet, pkg: "pkg.goo", wantErr: true},
		{name: "googet_trailing_dash", pm: pkgManagerGooGet, pkg: "google-compute-engine-windows-", wantErr: true},
		{name: "empty_name", pm: pkgManagerAPT, pkg: "", wantErr: true},
		{name: "shell_metachar", pm: pkgManagerAPT, pkg: "pkg;rm -rf /", wantErr: true},
		{name: "unknown_pm", pm: "zypper", pkg: "google-guest-agent", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validatePackageName(tc.pm, tc.pkg)
			if tc.wantErr && err == nil {
				t.Errorf("validatePackageName(%q, %q) = nil, want error", tc.pm, tc.pkg)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("validatePackageName(%q, %q) unexpected error: %v", tc.pm, tc.pkg, err)
			}
		})
	}
}

func TestValidateVersion(t *testing.T) {
	tests := []struct {
		name    string
		pm      string
		ver     string
		wantErr bool
	}{
		{name: "apt_valid", pm: pkgManagerAPT, ver: "1:20261203.01-g1"},
		{name: "apt_valid_tilde_plus", pm: pkgManagerAPT, ver: "1.0~rc1+git2"},
		{name: "apt_rejects_at", pm: pkgManagerAPT, ver: "20261203.01.0@1", wantErr: true},
		{name: "apt_rejects_caret", pm: pkgManagerAPT, ver: "20261203.01^post1-g1", wantErr: true},
		{name: "apt_rejects_underscore", pm: pkgManagerAPT, ver: "1.0_1", wantErr: true},
		{name: "dnf_valid", pm: pkgManagerDNF, ver: "20261203.01-g1.el9"},
		{name: "dnf_valid_caret", pm: pkgManagerDNF, ver: "20261203.01^post1-g1.el9"},
		{name: "dnf_rejects_at", pm: pkgManagerDNF, ver: "20261203.01.0@1", wantErr: true},
		{name: "dnf_rejects_rpm_suffix", pm: pkgManagerDNF, ver: "20261203.01.rpm", wantErr: true},
		{name: "googet_valid", pm: pkgManagerGooGet, ver: "20261203.01.0@1"},
		{name: "googet_valid_prerelease", pm: pkgManagerGooGet, ver: "20261203.01.0-rc1+build1@1"},
		{name: "googet_rejects_colon", pm: pkgManagerGooGet, ver: "1:20261203.01-g1", wantErr: true},
		{name: "googet_rejects_tilde", pm: pkgManagerGooGet, ver: "1.0.0~rc1@1", wantErr: true},
		{name: "googet_rejects_caret", pm: pkgManagerGooGet, ver: "1.0.0^post1@1", wantErr: true},
		{name: "googet_rejects_underscore", pm: pkgManagerGooGet, ver: "1.0.0_1@1", wantErr: true},
		{name: "googet_rejects_goo_suffix", pm: pkgManagerGooGet, ver: "1.0.0.GOO", wantErr: true},
		{name: "empty_version", pm: pkgManagerAPT, ver: "", wantErr: true},
		{name: "leading_dash", pm: pkgManagerAPT, ver: "-1.0", wantErr: true},
		{name: "trailing_dash", pm: pkgManagerAPT, ver: "1.0-", wantErr: true},
		{name: "shell_metachar", pm: pkgManagerDNF, ver: "1.0;id", wantErr: true},
		{name: "unknown_pm", pm: "zypper", ver: "1.0", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateVersion(tc.pm, tc.ver)
			if tc.wantErr && err == nil {
				t.Errorf("validateVersion(%q, %q) = nil, want error", tc.pm, tc.ver)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("validateVersion(%q, %q) unexpected error: %v", tc.pm, tc.ver, err)
			}
		})
	}
}

func TestStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "state.json")
	want := &downgradeState{
		Phase:           phaseDowngraded,
		PackageName:     defaultLinuxPackage,
		Arch:            "amd64",
		PackageManager:  pkgManagerAPT,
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
