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
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	defaultLinuxPackage   = "google-guest-agent"
	defaultWindowsPackage = "google-compute-engine-windows"

	phasePending    = "pending"
	phaseDowngraded = "downgraded"
	phaseFailed     = "failed"
)

var (
	// Strict allowlists prevent leading-dash option injection and unexpected
	// characters when passing metadata-derived values to package managers.
	validPackageName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+_-]{0,127}$`)
	validVersion     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+:~^_@-]{0,127}$`)
)

// downgradeState persists Boot 1 inputs, status, and errors across the reboot
// so Boot 2 can validate the resulting state and surface Boot 1 failures in
// JUnit output (CIT collects results from Boot 2).
type downgradeState struct {
	Phase           string `json:"phase"`
	PackageName     string `json:"package_name"`
	Arch            string `json:"arch,omitempty"`
	PackageManager  string `json:"package_manager"`
	OriginalVersion string `json:"original_version"`
	TargetVersion   string `json:"target_version"`
	BootID          string `json:"boot_id"`
	Error           string `json:"error,omitempty"`
}

func validatePackageName(name string) error {
	if !validPackageName.MatchString(name) {
		return fmt.Errorf("package name %q must match %s", name, validPackageName.String())
	}
	return nil
}

func validateVersion(ver string) error {
	if !validVersion.MatchString(ver) {
		return fmt.Errorf("version %q must match %s", ver, validVersion.String())
	}
	return nil
}

func isUnsignedDerivedImage(image string) bool {
	return strings.Contains(image, "-guest-agent-") || strings.Contains(image, "ciw")
}

func readState(path string) (*downgradeState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st downgradeState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("parsing state file %q: %w", path, err)
	}
	return &st, nil
}

func writeStateAtomic(path string, st *downgradeState) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating state directory %q: %w", dir, err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling state: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "state-*.tmp")
	if err != nil {
		return fmt.Errorf("creating temp state file: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("chmod temp state file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("writing temp state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("syncing temp state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("closing temp state file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("renaming state file into place: %w", err)
	}
	return nil
}
