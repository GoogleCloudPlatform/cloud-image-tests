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

package packagevalidation

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/GoogleCloudPlatform/cloud-image-tests"
	daisycompute "github.com/GoogleCloudPlatform/compute-daisy/compute"
)

func TestSetupWindows(t *testing.T) {
	srv, client, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.String() {
		case "/projects/fake-project?alt=json&prettyPrint=false":
			fmt.Fprint(w, `{"Name":"fake-project"}`)
		case "/projects/fake-project/zones/us-central1-a?alt=json&prettyPrint=false":
			fmt.Fprint(w, `{"Name":"us-central1-a"}`)
		case "/projects/fake-project/zones/us-central1-a/machineTypes/n1-standard-1?alt=json&prettyPrint=false":
			fmt.Fprint(w, `{"Name":"n1-standard-1"}`)
		case "/projects/windows-cloud/global/images/windows-server-2022-dc-v20261101?alt=json&prettyPrint=false":
			fmt.Fprint(w, `{"Name":"windows-server-2022-dc-v20261101","Architecture":"X86_64","GuestOsFeatures":[{"Type":"WINDOWS"}]}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintln(w, "unexpected request:", r.Method, r.URL)
		}
	}))
	if err != nil {
		t.Fatalf("NewTestClient() failed: %v", err)
	}
	t.Cleanup(srv.Close)

	twf, err := imagetest.NewTestWorkflow(&imagetest.TestWorkflowOpts{
		Client:   client,
		Name:     Name,
		Image:    "projects/windows-cloud/global/images/windows-server-2022-dc-v20261101",
		Timeout:  "30m",
		Project:  "fake-project",
		Zone:     "us-central1-a",
		X86Shape: "n1-standard-1",
	}, nil)
	if err != nil {
		t.Fatalf("NewTestWorkflow() failed: %v", err)
	}

	if err := TestSetup(twf); err != nil {
		t.Fatalf("TestSetup() = %v, want nil", err)
	}
}

func TestWindowsGooGetTestRouting(t *testing.T) {
	functionalityRe := regexp.MustCompile(googetFunctionalityTests)
	repairRe := regexp.MustCompile(googetRepairTests)
	functionalityDiscrete := strings.Split(googetFunctionalityTests, "|")
	repairDiscrete := strings.Split(googetRepairTests, "|")

	tests := []struct {
		testName          string
		wantFunctionality bool
		wantRepair        bool
	}{
		{testName: "TestGooGetRootPermissions", wantFunctionality: true, wantRepair: false},
		{testName: "TestSigned", wantFunctionality: true, wantRepair: false},
		{testName: "TestGooGetReinstallRepairsPermissions", wantFunctionality: false, wantRepair: true},
	}

	for _, tc := range tests {
		t.Run(tc.testName, func(t *testing.T) {
			if got := functionalityRe.MatchString(tc.testName); got != tc.wantFunctionality {
				t.Errorf("googetFunctionalityTests regex match(%q) = %t, want %t", tc.testName, got, tc.wantFunctionality)
			}
			if got := slices.Contains(functionalityDiscrete, tc.testName); got != tc.wantFunctionality {
				t.Errorf("googetFunctionalityTests discrete contains(%q) = %t, want %t", tc.testName, got, tc.wantFunctionality)
			}
			if got := repairRe.MatchString(tc.testName); got != tc.wantRepair {
				t.Errorf("googetRepairTests regex match(%q) = %t, want %t", tc.testName, got, tc.wantRepair)
			}
			if got := slices.Contains(repairDiscrete, tc.testName); got != tc.wantRepair {
				t.Errorf("googetRepairTests discrete contains(%q) = %t, want %t", tc.testName, got, tc.wantRepair)
			}
		})
	}
}
