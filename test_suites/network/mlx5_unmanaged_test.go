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

package network

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
)

const minSystemdPropertyVersion = 243

var (
	mlx5HelperPaths = []string{
		"/usr/lib/udev/google_mlx5_is_unmanaged",
		"/lib/udev/google_mlx5_is_unmanaged",
	}
	gceNetworkRulesPaths = []string{
		"/usr/lib/udev/rules.d/75-gce-network.rules",
		"/lib/udev/rules.d/75-gce-network.rules",
	}
	mlx5SystemdNetworkPaths = []string{
		"/usr/lib/systemd/network/05-gce-mlx5-unmanaged.network",
		"/lib/systemd/network/05-gce-mlx5-unmanaged.network",
	}
)

// TestMlx5UnmanagedConfig verifies packaging, udev rule ordering, systemd
// version gating, and PCI classification behavior for the bare-metal mlx5_core
// unmanaged helper shipped by guest-configs.
func TestMlx5UnmanagedConfig(t *testing.T) {
	utils.LinuxOnly(t)

	helperPath, info, err := firstExistingFile(mlx5HelperPaths)
	if err != nil {
		t.Fatalf("failed checking for google_mlx5_is_unmanaged: %v", err)
	}
	if helperPath == "" {
		ensureNoPartialMlx5Install(t)
		t.Skip("google_mlx5_is_unmanaged is not installed on this image")
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("%s is not a regular file (mode %v)", helperPath, info.Mode())
	}
	if info.Mode().Perm()&0111 == 0 {
		t.Fatalf("%s is not executable (mode %v)", helperPath, info.Mode().Perm())
	}

	t.Run("UdevRules", func(t *testing.T) {
		rulesPath, _, err := firstExistingFile(gceNetworkRulesPaths)
		if err != nil {
			t.Fatalf("failed checking for 75-gce-network.rules: %v", err)
		}
		if rulesPath == "" {
			t.Fatalf("75-gce-network.rules not found in %v", gceNetworkRulesPaths)
		}
		data, err := os.ReadFile(rulesPath)
		if err != nil {
			t.Fatalf("failed reading %s: %v", rulesPath, err)
		}
		checkMlx5UdevRules(t, rulesPath, string(data))
	})

	t.Run("SystemdNetworkDropIn", func(t *testing.T) {
		if _, err := exec.LookPath("systemctl"); err != nil {
			t.Skip("systemctl not available on this image")
		}
		out, err := exec.CommandContext(utils.Context(t), "systemctl", "--version").Output()
		if err != nil {
			t.Fatalf("systemctl --version failed: %v", err)
		}
		major, ok := parseSystemdMajorVersion(string(out))
		if !ok {
			t.Fatalf("could not parse systemd major version from %q", string(out))
		}

		if major < minSystemdPropertyVersion {
			for _, p := range mlx5SystemdNetworkPaths {
				_, err := os.Stat(p)
				if err == nil {
					t.Errorf("05-gce-mlx5-unmanaged.network must not be installed on systemd %d (< %d), found %s", major, minSystemdPropertyVersion, p)
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Errorf("failed checking %s: %v", p, err)
				}
			}
			return
		}

		dropInPath, _, err := firstExistingFile(mlx5SystemdNetworkPaths)
		if err != nil {
			t.Fatalf("failed checking for 05-gce-mlx5-unmanaged.network: %v", err)
		}
		if dropInPath == "" {
			t.Fatalf("05-gce-mlx5-unmanaged.network not found in %v on systemd %d (>= %d)", mlx5SystemdNetworkPaths, major, minSystemdPropertyVersion)
		}
		data, err := os.ReadFile(dropInPath)
		if err != nil {
			t.Fatalf("failed reading %s: %v", dropInPath, err)
		}
		checkMlx5SystemdDropIn(t, dropInPath, string(data))
	})

	t.Run("HelperBehavior", func(t *testing.T) {
		verifyMlx5Helper(t, helperPath)
	})
}

func firstExistingFile(paths []string) (string, os.FileInfo, error) {
	for _, p := range paths {
		info, err := os.Stat(p)
		if err == nil {
			return p, info, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", nil, err
		}
	}
	return "", nil, nil
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

func ensureNoPartialMlx5Install(t *testing.T) {
	t.Helper()
	for _, p := range gceNetworkRulesPaths {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatalf("failed reading %s: %v", p, err)
		}
		for _, raw := range strings.Split(string(data), "\n") {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if strings.Contains(line, "google_mlx5_is_unmanaged") {
				t.Fatalf("google_mlx5_is_unmanaged not found in %v, but %s references it", mlx5HelperPaths, p)
			}
		}
	}
	for _, p := range mlx5SystemdNetworkPaths {
		_, err := os.Stat(p)
		if err == nil {
			t.Fatalf("google_mlx5_is_unmanaged not found in %v, but %s is installed", mlx5HelperPaths, p)
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed checking %s: %v", p, err)
		}
	}
}

func checkMlx5UdevRules(t *testing.T, path, content string) {
	t.Helper()
	pfIdx, vfIdx, namingIdx := -1, -1, -1
	commonTokens := []string{
		`SUBSYSTEM=="net"`,
		`ACTION!="remove"`,
		`DRIVERS=="mlx5_core"`,
		`PROGRAM="google_mlx5_is_unmanaged %b"`,
		`ENV{NM_UNMANAGED}="1"`,
		`ENV{ID_NET_MANAGED_BY}="unmanaged"`,
	}

	for i, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if pfIdx == -1 && containsAll(line, commonTokens...) && strings.Contains(line, `ATTRS{device}=="0x1025"`) {
			pfIdx = i
		}
		if vfIdx == -1 && containsAll(line, commonTokens...) && strings.Contains(line, `ATTRS{physfn/device}=="0x1025"`) {
			vfIdx = i
		}
		if namingIdx == -1 && containsAll(line, `DRIVERS=="mlx5_core"`, "gce-nic-naming") {
			namingIdx = i
		}
	}

	if pfIdx == -1 {
		t.Errorf("%s is missing the mlx5_core PF unmanaged udev rule", path)
	}
	if vfIdx == -1 {
		t.Errorf("%s is missing the mlx5_core VF unmanaged udev rule", path)
	}
	if namingIdx == -1 {
		t.Errorf("%s is missing the mlx5_core gce-nic-naming udev rule", path)
		return
	}
	if pfIdx != -1 && pfIdx >= namingIdx {
		t.Errorf("%s places mlx5_core PF unmanaged rule (line %d) after gce-nic-naming (line %d)", path, pfIdx+1, namingIdx+1)
	}
	if vfIdx != -1 && vfIdx >= namingIdx {
		t.Errorf("%s places mlx5_core VF unmanaged rule (line %d) after gce-nic-naming (line %d)", path, vfIdx+1, namingIdx+1)
	}
}

func parseSystemdMajorVersion(output string) (int, bool) {
	firstLine, _, _ := strings.Cut(output, "\n")
	fields := strings.Fields(firstLine)
	if len(fields) < 2 || fields[0] != "systemd" {
		return 0, false
	}
	raw := fields[1]
	end := 0
	for end < len(raw) && raw[end] >= '0' && raw[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	v, err := strconv.Atoi(raw[:end])
	if err != nil {
		return 0, false
	}
	return v, true
}

func checkMlx5SystemdDropIn(t *testing.T, path, content string) {
	t.Helper()
	want := map[string]map[string]bool{
		"[Match]": {
			"Driver=mlx5_core mlx5e_rep":           false,
			"Property=ID_NET_MANAGED_BY=unmanaged": false,
		},
		"[Link]": {
			"RequiredForOnline=no": false,
			"Unmanaged=yes":        false,
		},
	}

	section := ""
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line
			continue
		}
		if entries, ok := want[section]; ok {
			if _, tracked := entries[line]; tracked {
				entries[line] = true
			}
		}
	}

	for sec, entries := range want {
		for line, seen := range entries {
			if !seen {
				t.Errorf("%s missing %q under %s", path, line, sec)
			}
		}
	}
}

func verifyMlx5Helper(t *testing.T, helperPath string) {
	t.Helper()
	ctx := utils.Context(t)

	// Exercise direct execution (shebang + executable bit) with invalid args.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "direct_missing_arg"},
		{name: "direct_invalid_bdf", args: []string{"not-a-bdf"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCommandExitCode(ctx, t, helperPath, tc.args...)
			if code != 1 {
				t.Errorf("%s %v exited %d, want 1 (stdout=%q stderr=%q)", helperPath, tc.args, code, stdout, stderr)
			}
			if stdout != "" {
				t.Errorf("%s %v wrote unexpected stdout %q", helperPath, tc.args, stdout)
			}
			if stderr != "" {
				t.Errorf("%s %v wrote unexpected stderr %q", helperPath, tc.args, stderr)
			}
		})
	}

	if _, err := exec.LookPath("bash"); err != nil {
		t.Fatalf("bash is required to execute %s: %v", helperPath, err)
	}

	fakeSysfs := t.TempDir()
	writeFakePCIDevice(t, fakeSysfs, "0001:03:00.0", "0x15b3", "0x1025", "")
	writeFakePCIDevice(t, fakeSysfs, "0001:03:00.1", "0x15b3", "0x1025", "")
	writeFakePCIDevice(t, fakeSysfs, "0001:03:00.4", "0x15b3", "0x101e", "0001:03:00.0")
	writeFakePCIDevice(t, fakeSysfs, "0002:03:00.0", "0x15b3", "0x1025", "")
	writeFakePCIDevice(t, fakeSysfs, "0002:03:00.4", "0x15b3", "0x101e", "0002:03:00.0")
	writeFakePCIDevice(t, fakeSysfs, "0003:00:04.0", "0x15b3", "0x101e", "")

	cases := []struct {
		name     string
		bdf      string
		wantExit int
	}{
		{name: "multi_pf_fn0", bdf: "0001:03:00.0", wantExit: 0},
		{name: "multi_pf_fn1", bdf: "0001:03:00.1", wantExit: 0},
		{name: "multi_pf_sriov_vf", bdf: "0001:03:00.4", wantExit: 0},
		{name: "single_pf_fn0", bdf: "0002:03:00.0", wantExit: 1},
		{name: "single_pf_sriov_vf", bdf: "0002:03:00.4", wantExit: 1},
		{name: "passthrough_vf_no_physfn", bdf: "0003:00:04.0", wantExit: 1},
		{name: "missing_device", bdf: "0009:00:00.0", wantExit: 1},
	}

	const invokeScript = `TEST=test; source "$1" || exit 99; sysfs_pci_devices_dir="$2"; main "$3"`
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runCommandExitCode(ctx, t, "bash", "-c", invokeScript, "_", helperPath, fakeSysfs, tc.bdf)
			if code != tc.wantExit {
				t.Errorf("google_mlx5_is_unmanaged %s exited %d, want %d (stdout=%q stderr=%q)", tc.bdf, code, tc.wantExit, stdout, stderr)
			}
			if stdout != "" {
				t.Errorf("google_mlx5_is_unmanaged %s wrote unexpected stdout %q", tc.bdf, stdout)
			}
			if stderr != "" {
				t.Errorf("google_mlx5_is_unmanaged %s wrote unexpected stderr %q", tc.bdf, stderr)
			}
		})
	}
}

func writeFakePCIDevice(t *testing.T, root, bdf, vendor, device, physfn string) {
	t.Helper()
	dir := filepath.Join(root, bdf)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("failed creating fake PCI dir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vendor"), []byte(vendor+"\n"), 0644); err != nil {
		t.Fatalf("failed writing vendor for %s: %v", bdf, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device"), []byte(device+"\n"), 0644); err != nil {
		t.Fatalf("failed writing device for %s: %v", bdf, err)
	}
	if physfn != "" {
		if err := os.Symlink(filepath.Join("..", physfn), filepath.Join(dir, "physfn")); err != nil {
			t.Fatalf("failed creating physfn symlink for %s: %v", bdf, err)
		}
	}
}

func runCommandExitCode(ctx context.Context, t *testing.T, name string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return 0, stdout.String(), stderr.String()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), stdout.String(), stderr.String()
	}
	t.Fatalf("failed running %s %v: %v (stderr=%q)", name, args, err, stderr.String())
	return -1, "", ""
}
