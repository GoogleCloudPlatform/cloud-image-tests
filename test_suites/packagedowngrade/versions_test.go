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
	"strings"
	"testing"
)

func TestCompareDebVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1:20261115.00-g1", "1:20261203.01-g1", -1},
		{"1:20261203.01-g1", "1:20261203.01-g1", 0},
		{"2:20250101.00-g1", "1:20261203.01-g1", 1},
		{"1:20261203.01~rc1-g1", "1:20261203.01-g1", -1},
		{"1:20261203.2-g1", "1:20261203.10-g1", -1},
		{"1:20261203.01-g1", "1:20261203.01-g2", -1},
		{"1.0", "1.0-0", 0},
		{"1.0-0~rc1", "1.0", -1},
		{"0001:1.0-1", "1:1.0-1", 0},
		{"2147483647:1.0-1", "2147483647:1.0-1", 0},
	}
	for _, tc := range tests {
		got, err := compareDebVersions(tc.a, tc.b)
		if err != nil {
			t.Errorf("compareDebVersions(%q, %q) unexpected error: %v", tc.a, tc.b, err)
			continue
		}
		if got != tc.want {
			t.Errorf("compareDebVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCompareDebVersionsInvalid(t *testing.T) {
	invalid := []string{
		"",
		"-y",
		"--allow-unauthenticated",
		"1:-1",
		"1.0-",
		":1.0",
		"abc:1.0",
		"abc-1",
		"1.0-1;id",
		"1.0-1\n",
		" 1.0-1",
		"2147483648:1.0-1",
	}
	for _, bad := range invalid {
		if got, err := compareDebVersions(bad, "1:20261203.01-g1"); err == nil {
			t.Errorf("compareDebVersions(%q, valid) = (%d, nil), want error", bad, got)
		}
		if got, err := compareDebVersions("1:20261203.01-g1", bad); err == nil {
			t.Errorf("compareDebVersions(valid, %q) = (%d, nil), want error", bad, got)
		}
	}
}

func TestDebVersionIdentity(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"0:1.0-1", "1.0-1"},
		{"0001:1.0-1", "1:1.0-1"},
		{"0:1:2", "0:1:2"},
		{"00:1:2", "0:1:2"},
		{"1:2", "1:2"},
		{"0:1.0:2", "0:1.0:2"},
		{"0:0:1", "0:0:1"},
	}
	for _, tc := range tests {
		got, err := debVersionIdentity(tc.in)
		if err != nil {
			t.Errorf("debVersionIdentity(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("debVersionIdentity(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if cmpRes, err := compareDebVersions(got, tc.in); err != nil || cmpRes != 0 {
			t.Errorf("compareDebVersions(%q, %q) = (%d, %v), want (0, nil)", got, tc.in, cmpRes, err)
		}
	}
}

func TestCompareRPMVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"20261115.00-g1.el9", "20261203.01-g1.el9", -1},
		{"0:20261203.01-g1.el9", "(none):20261203.01-g1.el9", 0},
		{"1:20250101.00-g1.el9", "20261203.01-g1.el9", 1},
		{"20261203.01~beta-g1.el9", "20261203.01-g1.el9", -1},
		{"1.0-1", "1.0~beta-1", 1},
		{"1.0~alpha-1", "1.0~beta-1", -1},
		{"20261203.01-g1.el9", "20261203.01^post1-g1.el9", -1},
		{"1.0a-1", "1.0.1-1", -1},
		{"1.0.1-1", "1.0a-1", 1},
		{"1.0a-1", "1.0^post1-1", 1},
		{"1.0^post1-1", "1.0^post2-1", -1},
		{"1.0^post1-1", "1.0.1-1", -1},
		{"1.0.1-1", "1.0^post1-1", 1},
		{"1.0.1-1", "1.0-1", 1},
		{"1.0-1.el9", "1.0-2.el9", -1},
		{"1.0", "1.0", 0},
		{"1.0", "1.0-~rc1", -1},
		{"1.0-~rc1", "1.0", 1},
		{"1.0", "1.0-.", -1},
		{"1.0-.", "1.0", 1},
	}
	for _, tc := range tests {
		got, err := compareRPMVersions(tc.a, tc.b)
		if err != nil {
			t.Errorf("compareRPMVersions(%q, %q) unexpected error: %v", tc.a, tc.b, err)
			continue
		}
		if got != tc.want {
			t.Errorf("compareRPMVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCompareRPMVersionsInvalid(t *testing.T) {
	invalid := []string{
		"",
		"-y",
		"--allow-unauthenticated",
		"1:-1",
		"1.0-",
		".1-1",
		"~1-1",
		"^1-1",
		"_1-1",
		"1.0-2-3",
		"1:2:3-1",
		"1.0-1;id",
		"1.0-1\n",
		strings.Repeat("0", 200) + ":1.0-1",
	}
	for _, bad := range invalid {
		if got, err := compareRPMVersions(bad, "20261203.01-g1.el9"); err == nil {
			t.Errorf("compareRPMVersions(%q, valid) = (%d, nil), want error", bad, got)
		}
		if got, err := compareRPMVersions("20261203.01-g1.el9", bad); err == nil {
			t.Errorf("compareRPMVersions(valid, %q) = (%d, nil), want error", bad, got)
		}
	}
}

func TestNormalizeRPMEVR(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"(none):20261203.01-g1.el9", "20261203.01-g1.el9"},
		{"0:20261203.01-g1.el9", "20261203.01-g1.el9"},
		{"00:20261203.01-g1.el9", "20261203.01-g1.el9"},
		{" 0:20261203.01-g1.el9\n", "20261203.01-g1.el9"},
		{"1:20261203.01-g1.el9", "1:20261203.01-g1.el9"},
		{"20261203.01-g1.el9", "20261203.01-g1.el9"},
		{"0:", "0:"},
		{"(none):", "(none):"},
		{"(none):0:", "(none):0:"},
		{"0: ", "0:"},
		{"(none):0:1.0-1", "(none):0:1.0-1"},
		{"0:1:1.0-1", "0:1:1.0-1"},
		{"0:(none):1.0-1", "0:(none):1.0-1"},
		{"0: 1.0-1", "0: 1.0-1"},
		{strings.Repeat("0", 200) + ":1.0-1", strings.Repeat("0", 200) + ":1.0-1"},
	}
	for _, tc := range tests {
		if got := normalizeRPMEVR(tc.in); got != tc.want {
			t.Errorf("normalizeRPMEVR(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCompareGooGetVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"20261115.00.0@1", "20261203.01.0@1", -1},
		{"20261203.01.0@1", "20261203.01.0@2", -1},
		{"20261203.01.0@1", "20261203.1.0@1", 0},
		{"20261203.01.0-rc1@1", "20261203.01.0@1", -1},
		{"20261204.00.0@1", "20261203.01.0@9", 1},
		{"1.0.0-1.2@1", "1.0.0-1.1@1", 1},
		{"1.0.0-1@1", "1.0.0-1.2@1", -1},
		{"1.0.0-0@1", "1.0.0-1@1", -1},
		{"1.0.0-0a@1", "1.0.0-1a@1", -1},
		{"1.0.0-alpha@1", "1.0.0-beta@1", -1},
		{"1@1", "1.0.0@1", 0},
		{"1.2@1", "1.2.0@1", 0},
		{"1.2@1", "1.2.1@1", -1},
		{"1.2.3-rc1+build.1@1", "1.2.3@1", -1},
		{"1.2.3-rc1+build.1@1", "1.2.3-rc1+build.2@1", 0},
		{"1.2.3+build.01@1", "1.2.3+build.02@1", 0},
	}
	for _, tc := range tests {
		got, err := compareGooGetVersions(tc.a, tc.b)
		if err != nil {
			t.Errorf("compareGooGetVersions(%q, %q) unexpected error: %v", tc.a, tc.b, err)
			continue
		}
		if got != tc.want {
			t.Errorf("compareGooGetVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCompareGooGetVersionsInvalid(t *testing.T) {
	invalid := []string{
		"",
		" 1.2.3@1",
		"1.2.3@1\n",
		"1.2.3-",
		"1.2.3-+build",
		"1.2.3+",
		"1.2.3-rc..1@1",
		"1.2.3-rc1;id@1",
		"1.2.3+build;id@1",
		"1.2.3+build+extra@1",
		"1.2.3@-1",
		"1.2.3@+1",
		"1.2.3@",
		"1.2.3@9223372036854775808",
		"1.2.3.4@1",
		"1.0.0-01@1",
		"1.0.0-01.2@1",
		"18446744073709551616.0.0@1",
		"1.0.0-18446744073709551616@1",
	}
	for _, bad := range invalid {
		if got, err := compareGooGetVersions(bad, "20261203.01.0@1"); err == nil {
			t.Errorf("compareGooGetVersions(%q, valid) = (%d, nil), want error", bad, got)
		}
		if got, err := compareGooGetVersions("20261203.01.0@1", bad); err == nil {
			t.Errorf("compareGooGetVersions(valid, %q) = (%d, nil), want error", bad, got)
		}
	}
}

func TestVersionComparatorOrderProperties(t *testing.T) {
	chains := []struct {
		name     string
		cmp      versionCompareFunc
		versions []string // strictly increasing order
	}{
		{
			name: "debian",
			cmp:  compareDebVersions,
			versions: []string{
				"1:20261101.00-g1",
				"1:20261115.00~rc1-g1",
				"1:20261115.00-g1",
				"1:20261203.2-g1",
				"1:20261203.10-g1",
				"2:20250101.00-g1",
			},
		},
		{
			name: "rpm",
			cmp:  compareRPMVersions,
			versions: []string{
				"20261115.00~beta-g1.el9",
				"20261115.00-g1.el9",
				"20261115.00^post1-g1.el9",
				"20261203.01-g1.el9",
				"1:20250101.00-g1.el9",
			},
		},
		{
			name: "googet",
			cmp:  compareGooGetVersions,
			versions: []string{
				"1.0.0-0@1",
				"1.0.0-1@1",
				"1.0.0-1.1@1",
				"1.0.0-1.2@1",
				"1.0.0-rc1@1",
				"1.0.0@1",
				"1.0.0@2",
				"20261203.01.0@1",
			},
		},
	}
	for _, chain := range chains {
		t.Run(chain.name, func(t *testing.T) {
			for i, a := range chain.versions {
				got, err := chain.cmp(a, a)
				if err != nil || got != 0 {
					t.Errorf("%s(%q, %q) = (%d, %v), want (0, nil)", chain.name, a, a, got, err)
				}
				for j := i + 1; j < len(chain.versions); j++ {
					b := chain.versions[j]
					ab, err := chain.cmp(a, b)
					if err != nil || ab != -1 {
						t.Errorf("%s(%q, %q) = (%d, %v), want (-1, nil)", chain.name, a, b, ab, err)
					}
					ba, err := chain.cmp(b, a)
					if err != nil || ba != 1 {
						t.Errorf("%s(%q, %q) = (%d, %v), want (1, nil)", chain.name, b, a, ba, err)
					}
				}
			}
		})
	}
}

func TestSelectDowngradeTarget(t *testing.T) {
	debAvail := []string{"1:20261203.01-g1", "1:20261101.00-g1", "1:20261115.00-g1", "1:20261115.00-g1", "1:20261210.00-g1"}
	rpmAvail := []string{"0:20261203.01-g1.el9", "0:20261115.00-g1.el9", "(none):20261101.00-g1.el9"}
	gooAvail := []string{"20261203.01.0@1", "20261115.00.0@1", "20261101.00.0@1"}

	tests := []struct {
		name      string
		installed string
		pinned    string
		available []string
		scheme    *versionScheme
		want      string
		wantErr   bool
	}{
		{
			name:      "debian_auto_n_minus_1",
			installed: "1:20261203.01-g1",
			available: debAvail,
			scheme:    debVersionScheme,
			want:      "1:20261115.00-g1",
		},
		{
			name:      "debian_pinned",
			installed: "1:20261203.01-g1",
			pinned:    "1:20261101.00-g1",
			available: debAvail,
			scheme:    debVersionScheme,
			want:      "1:20261101.00-g1",
		},
		{
			name:      "rpm_auto_n_minus_1",
			installed: "20261203.01-g1.el9",
			available: rpmAvail,
			scheme:    rpmVersionScheme,
			want:      "20261115.00-g1.el9",
		},
		{
			name:      "rpm_pinned_epoch_equivalent",
			installed: "20261203.01-g1.el9",
			pinned:    "20261115.00-g1.el9",
			available: rpmAvail,
			scheme:    rpmVersionScheme,
			want:      "20261115.00-g1.el9",
		},
		{
			name:      "rpm_pinned_none_epoch_normalized",
			installed: "20261203.01-g1.el9",
			pinned:    "20261101.00-g1.el9",
			available: rpmAvail,
			scheme:    rpmVersionScheme,
			want:      "20261101.00-g1.el9",
		},
		{
			name:      "rpm_pinned_separator_mismatch_rejected",
			installed: "2.0-1.el9",
			pinned:    "1_0-1+el9",
			available: []string{"2.0-1.el9", "1.0-1.el9"},
			scheme:    rpmVersionScheme,
			wantErr:   true,
		},
		{
			name:      "googet_pinned_leading_zero_equivalent",
			installed: "20261203.01.0@1",
			pinned:    "20261115.0.0@1",
			available: gooAvail,
			scheme:    gooGetVersionScheme,
			want:      "20261115.00.0@1",
		},
		{
			name:      "googet_pinned_prerelease_equivalent",
			installed: "1.0.0@1",
			pinned:    "1.0.0-rc1@1",
			available: []string{"1.0.0@1", "1.00.0-rc1@1"},
			scheme:    gooGetVersionScheme,
			want:      "1.00.0-rc1@1",
		},
		{
			name:      "googet_pinned_build_metadata_mismatch_rejected",
			installed: "2.0.0@1",
			pinned:    "1.2.3+build.2@1",
			available: []string{"2.0.0@1", "1.2.3+build.1@1"},
			scheme:    gooGetVersionScheme,
			wantErr:   true,
		},
		{
			name:      "googet_pinned_ambiguous_equivalents_rejected",
			installed: "20261203.01.0@1",
			pinned:    "20261115.0.0@1",
			available: []string{"20261203.01.0@1", "20261115.00.0@1", "20261115.000.0@1"},
			scheme:    gooGetVersionScheme,
			wantErr:   true,
		},
		{
			name:      "googet_unpinned_tie_breaks_deterministically",
			installed: "20261203.01.0@1",
			available: []string{"20261203.01.0@1", "20261115.00.0@1", "20261115.0.0@1"},
			scheme:    gooGetVersionScheme,
			want:      "20261115.0.0@1",
		},
		{
			name:      "single_version_repo",
			installed: "1:20261203.01-g1",
			available: []string{"1:20261203.01-g1"},
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "pinned_equal_installed",
			installed: "1:20261203.01-g1",
			pinned:    "1:20261203.01-g1",
			available: debAvail,
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "pinned_newer_than_installed",
			installed: "1:20261203.01-g1",
			pinned:    "1:20261210.00-g1",
			available: debAvail,
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "pinned_absent_from_available",
			installed: "1:20261203.01-g1",
			pinned:    "1:20200101.00-g1",
			available: debAvail,
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "empty_installed",
			installed: "",
			available: debAvail,
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "whitespace_trailing_newline_installed",
			installed: "1:20261203.01-g1\n",
			available: []string{"1:20261203.01-g1"},
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "whitespace_pinned",
			installed: "1:20261203.01-g1",
			pinned:    " 1:20261115.00-g1 ",
			available: debAvail,
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "nil_scheme",
			installed: "1:20261203.01-g1",
			available: debAvail,
			scheme:    nil,
			wantErr:   true,
		},
		{
			name:      "malformed_candidate_fails_closed",
			installed: "1:20261203.01-g1",
			available: []string{"--allow-unauthenticated", "1:20261115.00-g1"},
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "pinned_malformed_candidate_fails_closed",
			installed: "1:20261203.01-g1",
			pinned:    "1:20261115.00-g1",
			available: []string{"1:20261115.00-g1", "--allow-unauthenticated"},
			scheme:    debVersionScheme,
			wantErr:   true,
		},
		{
			name:      "rpm_malformed_bare_epoch_pin_fails_closed",
			installed: "20261203.01-g1.el9",
			pinned:    "0:",
			available: rpmAvail,
			scheme:    rpmVersionScheme,
			wantErr:   true,
		},
		{
			name:      "rpm_malformed_bare_epoch_available_fails_closed",
			installed: "20261203.01-g1.el9",
			available: []string{"0:", "20261115.00-g1.el9"},
			scheme:    rpmVersionScheme,
			wantErr:   true,
		},
		{
			name:      "rpm_overlong_zero_epoch_rejected",
			installed: strings.Repeat("0", 200) + ":20261203.01-g1.el9",
			available: rpmAvail,
			scheme:    rpmVersionScheme,
			wantErr:   true,
		},
		{
			name:      "overlong_version_rejected",
			installed: "1:" + strings.Repeat("1", 128),
			available: debAvail,
			scheme:    debVersionScheme,
			wantErr:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectDowngradeTarget(tc.installed, tc.pinned, tc.available, tc.scheme)
			if tc.wantErr {
				if err == nil {
					t.Errorf("selectDowngradeTarget(%q, %q, %v) = (%q, nil), want error", tc.installed, tc.pinned, tc.available, got)
				}
				return
			}
			if err != nil {
				t.Errorf("selectDowngradeTarget(%q, %q, %v) unexpected error: %v", tc.installed, tc.pinned, tc.available, err)
				return
			}
			if got != tc.want {
				t.Errorf("selectDowngradeTarget(%q, %q, %v) = %q, want %q", tc.installed, tc.pinned, tc.available, got, tc.want)
			}
		})
	}
}

func TestSelectDowngradeTargetSurfacesParseErrorsOnEmptyAvailable(t *testing.T) {
	if _, err := selectDowngradeTarget("1.0:2", "", nil, debVersionScheme); err == nil || !strings.Contains(err.Error(), "invalid installed version") {
		t.Errorf("expected parse error for malformed installed with empty available, got %v", err)
	}
	if _, err := selectDowngradeTarget("1:20261203.01-g1", "1.0:2", nil, debVersionScheme); err == nil || !strings.Contains(err.Error(), "invalid target version") {
		t.Errorf("expected parse error for malformed pinned with empty available, got %v", err)
	}
}
