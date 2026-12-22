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

// Package packagedowngrade tests n to n-1 package version downgrade
// functionality and security invariants across a VM reboot.
package packagedowngrade

import (
	"flag"
	"fmt"

	"github.com/GoogleCloudPlatform/cloud-image-tests"
	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
	"github.com/GoogleCloudPlatform/compute-daisy"
	"google.golang.org/api/compute/v1"
)

// Name is the name of the test package. It must match the directory name.
var Name = "packagedowngrade"

const (
	metaPackageKey        = "_pkgdowngrade_package"
	metaTargetVersionKey  = "_pkgdowngrade_target_version"
	metaFailOnWarningsKey = "_pkgdowngrade_fail_on_warnings"
)

var (
	targetPackage  = flag.String("packagedowngrade_package", "", "Package name to downgrade. Defaults to google-guest-agent on Linux and google-compute-engine-windows on Windows.")
	targetVersion  = flag.String("packagedowngrade_target_version", "", "Optional explicit package version to downgrade to. Must be strictly older than installed and available in configured repositories; defaults to n-1.")
	failOnWarnings = flag.Bool("packagedowngrade_fail_on_warnings", false, "If true, fail the AgentLogs check on guest-agent warning entries in addition to errors.")
)

// packageManagerForImage returns the package manager used for img, or "" when
// img is not covered by downgrade validation.
func packageManagerForImage(img *compute.Image) string {
	if img == nil {
		return ""
	}
	if utils.HasFeature(img, "WINDOWS") {
		if utils.Is32BitWindows(img.Name) {
			return ""
		}
		return pkgManagerGooGet
	}
	if utils.IsDebian(img.Name) {
		return pkgManagerAPT
	}
	if utils.IsEL(img.Name) {
		return pkgManagerDNF
	}
	return ""
}

// isSupportedImage reports whether img uses Google-managed guest environment
// packages covered by downgrade validation (Debian, EL families, and 64-bit
// Windows). Vendor-packaged distros (Ubuntu, SLES, openSUSE) and immutable or
// unsupported images (COS, Fedora, 32-bit Windows) are excluded.
func isSupportedImage(img *compute.Image) bool {
	return packageManagerForImage(img) != ""
}

func buildInstanceMetadata(pkg, ver string, failOnWarn bool) map[string]string {
	meta := map[string]string{
		// ShouldRebootDuringTest makes Boot 1 signal first-boot-key instead of
		// test-complete so Daisy waits for Boot 2 results after vm.Reboot().
		imagetest.ShouldRebootDuringTest: "true",
	}
	if pkg != "" {
		meta[metaPackageKey] = pkg
	}
	if ver != "" {
		meta[metaTargetVersionKey] = ver
	}
	if failOnWarn {
		meta[metaFailOnWarningsKey] = "true"
	}
	return meta
}

// TestSetup sets up the two-boot package downgrade workflow.
func TestSetup(t *imagetest.TestWorkflow) error {
	pm := packageManagerForImage(t.Image)
	if pm == "" {
		imgName := "unknown"
		if t.Image != nil {
			imgName = t.Image.Name
		}
		t.Skip(fmt.Sprintf("package downgrade test is not supported on image %q", imgName))
		return nil
	}
	if *targetPackage != "" {
		if err := validatePackageName(pm, *targetPackage); err != nil {
			return fmt.Errorf("invalid -packagedowngrade_package: %w", err)
		}
	}
	if *targetVersion != "" {
		if err := validateVersion(pm, *targetVersion); err != nil {
			return fmt.Errorf("invalid -packagedowngrade_target_version: %w", err)
		}
	}

	inst := &daisy.Instance{
		Metadata: buildInstanceMetadata(*targetPackage, *targetVersion, *failOnWarnings),
	}
	diskType := imagetest.DiskTypeNeeded(t.MachineType.Name)
	vm, err := t.CreateTestVMFromInstance(inst, []*compute.Disk{{Name: "pkgdowngrade", Type: diskType}})
	if err != nil {
		return err
	}
	if err := vm.Reboot(); err != nil {
		return err
	}
	vm.RunTests("^TestPackageDowngrade$")
	return nil
}
