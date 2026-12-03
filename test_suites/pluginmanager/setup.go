// Copyright 2024 Google LLC.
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

// Package pluginmanager contains the test suite for testing the Plugin Manager
// related features.
package pluginmanager

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"

	"github.com/GoogleCloudPlatform/cloud-image-tests"
	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
	daisy "github.com/GoogleCloudPlatform/compute-daisy"
	"google.golang.org/api/compute/v1"
)

// Name is the name of the test package. It must match the directory name.
var Name = "pluginmanager"

const (
	// vmExtLabelKey is the instance label the lifecycle test's policy selects
	// on; vmExtLabelMetadataKey tells the guest the value it was given.
	vmExtLabelKey         = "cit-vmext"
	vmExtLabelMetadataKey = "cit-vmext-label"
	// vmExtHybridMetadataKey tells the lifecycle VM whether the image runs the
	// legacy agent beside the plugin manager.
	vmExtHybridMetadataKey = "cit-vmext-hybrid"
	vmExtExtension         = "ops-agent"
)

// TestVMExtensionLifecycle runs where all of the following hold and skips
// with a reason otherwise:
//
//   - The extension has a build for the OS. ops-agent covers
//     https://cloud.google.com/logging/docs/agent/ops-agent#supported_operating_systems;
//     elsewhere the VM extension service reports INCOMPATIBLE and nothing
//     installs. vmExtUnsupportedImages lists the known OS gaps and temporary
//     skips.
//   - The guest agent on the image has the plugin manager (ggactl_plugin).
//   - The VM service account may create VM extension policies and the project
//     has the extension's APIs enabled (test_suites/README.md).
//
// TestSetup also leaves the test out on machine types with bundled Local SSD
// (hasBundledLocalSSD), because the reboot step cannot stop those VMs.
var vmExtUnsupportedImages = []struct {
	reason string
	match  func(image string) bool
}{
	{"ops-agent has no COS build", utils.IsCOS},
	{"ops-agent has no Windows client build", utils.IsWindowsClient},
	{"ops-agent has no Oracle Linux build", utils.IsOracle},
	{"ops-agent has no builds for Ubuntu interim releases", isUbuntuInterim},
	{"ops-agent has no SLES 16 build", isSLES16},
	// TODO(b/496593572): Re-enable on SLES 15 once guest-agent handles disabled cgroup controllers.
	{"b/496593572: SLES 15 fails ops-agent launch when cgroupv2 memory controller is disabled", isSLES15},
}

func vmExtUnsupportedReason(image string) string {
	for _, u := range vmExtUnsupportedImages {
		if u.match(image) {
			return u.reason
		}
	}
	return ""
}

// ubuntuRelease captures the YY and MM of an Ubuntu image name, for example
// ubuntu-2604-resolute or testing-ubuntu-guest-2404-noble.
var ubuntuRelease = regexp.MustCompile(`ubuntu\D*(\d\d)(\d\d)`)

// isUbuntuInterim reports Ubuntu releases other than the YY.04 LTS releases of
// even years.
func isUbuntuInterim(image string) bool {
	m := ubuntuRelease.FindStringSubmatch(image)
	if m == nil {
		return false
	}
	year, _ := strconv.Atoi(m[1])
	return m[2] != "04" || year%2 != 0
}

// isSLES15 reports SLES 15 images (including sles-15-* and sles-sap-15-*).
func isSLES15(image string) bool {
	return strings.Contains(image, "sles-15") || strings.Contains(image, "sles-sap-15")
}

// isSLES16 reports SLES 16 images (including sles-16-* and sles-sap-16-*).
func isSLES16(image string) bool {
	return strings.Contains(image, "sles-16") || strings.Contains(image, "sles-sap-16")
}

// hasBundledLocalSSD reports machine types that always come with Local SSD,
// such as c3-standard-88-lssd, u4c-highcpu-120-lssd-metal,
// z4d-highmem-384-standardlssd, and the Z3 series.
func hasBundledLocalSSD(machineType string) bool {
	return strings.Contains(machineType, "lssd") || strings.HasPrefix(machineType, "z3-")
}

// TestSetup sets up the test workflow.
func TestSetup(t *imagetest.TestWorkflow) error {
	defaultVM, err := t.CreateTestVM("plugincleanup")
	if err != nil {
		return err
	}
	defaultVM.RunTests("TestPluginCleanup")

	// SLES and Ubuntu images ship the guest agent without the core plugin.
	// Images built by the guest-agent pipeline install it.
	hybrid := !strings.Contains(t.Image.Name, "guest-agent") && (strings.Contains(t.Image.Name, "sles") || strings.Contains(t.Image.Name, "ubuntu"))
	if hybrid {
		noCorePluginVM, err := t.CreateTestVM("nocoreplugin")
		if err != nil {
			return err
		}
		noCorePluginVM.RunTests("TestPluginManagerNoCorePlugin")
	} else {
		localPluginVM, err := t.CreateTestVM("localplugin")
		if err != nil {
			return err
		}
		localPluginVM.RunTests("TestLocalPlugin")
		pluginStopVM, err := t.CreateTestVM("pluginstop")
		if err != nil {
			return err
		}
		pluginStopVM.RunTests("TestCorePluginStop")
		disableACSVM, err := t.CreateTestVM("acsdisabled")
		if err != nil {
			return err
		}
		disableACSVM.RunTests("TestACSDisabled")
	}

	// Skip TestVMExtensionLifecycle on Local SSD machine types such as the
	// baremetal u4c-highcpu-120-lssd-metal: its reboot uses a Daisy stop that
	// cannot set discard-local-ssd, so GCE rejects it.
	if t.MachineType != nil && hasBundledLocalSSD(t.MachineType.Name) {
		return nil
	}

	// A label only this VM carries, so policies from other runs in the zone
	// never select it.
	label := fmt.Sprintf("%x", rand.Uint64())
	inst := &daisy.Instance{}
	inst.Labels = map[string]string{vmExtLabelKey: label}
	inst.Metadata = map[string]string{
		imagetest.ShouldRebootDuringTest: "true",
		vmExtLabelMetadataKey:            label,
		vmExtHybridMetadataKey:           strconv.FormatBool(hybrid),
	}
	lifecycleVM, err := t.CreateTestVMFromInstance(inst, []*compute.Disk{{Name: "vmextlifecycle"}})
	if err != nil {
		return err
	}
	lifecycleVM.AddScope("https://www.googleapis.com/auth/cloud-platform")
	lifecycleVM.RunTests("TestVMExtensionLifecycle")
	return lifecycleVM.Reboot()
}
