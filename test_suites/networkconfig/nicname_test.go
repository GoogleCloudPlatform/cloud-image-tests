// Copyright 2026 Google LLC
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

// Package networkconfig is a CIT suite for testing the guest network configuration of machines.
package networkconfig

import (
	"testing"

	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
	"github.com/GoogleCloudPlatform/cloud-image-tests/utils/networkutils"
)

func TestNICNames(t *testing.T) {
	ctx := utils.Context(t)
	mdsIfaces, err := networkutils.ListMDSIfaces(ctx)
	if err != nil {
		t.Fatalf("ListMDSIfaces(ctx) = err %v want nil", err)
	}
	if len(mdsIfaces) == 0 {
		t.Fatalf("no network interfaces found in metadata")
	}

	configExpectations, err := parseConfigExpectations()
	if err != nil {
		t.Fatalf("parseConfigExpectations() = err %v want nil", err)
	}
	constraints, err := guestOSConstraints(ctx, configExpectations.GetGuestOsConstraints())
	if err != nil {
		t.Fatalf("guestOSConstraints(ctx, ...) = err: %v, want nil", err)
	}

	seenIfaceNames := make(map[string]bool)
	for _, mdsIface := range mdsIfaces {
		if mdsIface.NICType == networkutils.NICTypeIRDMA && !constraints.GetIncludesIrdmaDriver() {
			t.Logf("Skipping IRDMA interface %s: guest OS does not include an IRDMA driver", mdsIface.MAC)
			continue
		}

		systemIface, err := utils.GetInterfaceByMAC(mdsIface.MAC)
		if err != nil {
			t.Errorf("GetInterfaceByMAC(%q) = err %v want nil", mdsIface.MAC, err)
			continue
		}

		if seenIfaceNames[systemIface.Name] {
			t.Errorf("duplicate NIC name %q found", systemIface.Name)
		}
		seenIfaceNames[systemIface.Name] = true

		t.Run(systemIface.Name, func(t *testing.T) {
			regex, err := networkutils.ExpectedNICRegex(mdsIface.NICType)
			if err != nil {
				t.Errorf("ExpectedNICRegex(%q) = err %v want nil", mdsIface.NICType, err)
				return
			}

			if regex.MatchString(systemIface.Name) {
				t.Logf("NIC name %q matches naming expectations for NIC type %q", systemIface.Name, mdsIface.NICType)
			} else {
				t.Errorf("NIC name %q does not match expected regex %q for NIC type %q", systemIface.Name, regex.String(), mdsIface.NICType)
			}
		})
	}
}
