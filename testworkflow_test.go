// Copyright 2021 Google LLC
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

package imagetest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
	daisy "github.com/GoogleCloudPlatform/compute-daisy"
	daisycompute "github.com/GoogleCloudPlatform/compute-daisy/compute"
	"github.com/google/go-cmp/cmp"
	computeBeta "google.golang.org/api/compute/v0.beta"
	"google.golang.org/api/compute/v1"
)

// Return an empty test workflow.
func NewTestWorkflowForUnitTest(name, image, timeout string) *TestWorkflow {
	t := &TestWorkflow{}
	t.Name = name
	t.Image = &compute.Image{}
	t.ImageURL = image
	t.MachineType = &compute.MachineType{}
	t.Project = &compute.Project{}
	t.Zone = &compute.Zone{}
	t.wf = daisy.New()
	t.wf.DefaultTimeout = timeout
	return t
}

func TestAddNewVMStep(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	step, _, err := twf.addNewVMStep([]*compute.Disk{&compute.Disk{Name: "test"}}, &daisy.Instance{})
	if err != nil {
		t.Errorf("failed to add new VM step to test workflow: %v", err)
	}

	if step.CreateInstances == nil {
		t.Fatal("CreateInstances step is missing")
	}
	instances := step.CreateInstances.Instances
	if len(instances) != 1 {
		t.Errorf("CreateInstances step does not contain only 1 instance: %d found", len(instances))
	}
	if instances[0].Name != "test" {
		t.Error("CreateInstances step is malformed")
	}
	if instances[0].Disks == nil || len(instances[0].Disks) != 1 {
		t.Error("CreateInstances step does not contain a disk.")
	}

	// Counter is at 0 at this time.
	vmStep, ok := twf.wf.Steps["create-vms-0"]
	if !ok {
		t.Fatalf("addNewVMStep(disk, inst) failed to add new create-vms step")
	}
	if vmStep != step {
		t.Fatalf("addNewVMStep(disk, inst) returned an unexpected step.")
	}
}

func TestAddStartStep(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	step, err := twf.addStartStep("stepname", "vmname")
	if err != nil {
		t.Errorf("failed to add start step to test workflow: %v", err)
	}
	if step.StartInstances == nil {
		t.Fatal("StartInstances step is missing")
	}
	if len(step.StartInstances.Instances) != 1 {
		t.Error("StartInstances step is malformed")
	}
	if step.StartInstances.Instances[0] != "vmname" {
		t.Error("StartInstances step is malformed")
	}
	if stepFromWF, ok := twf.wf.Steps["start-stepname"]; !ok || step != stepFromWF {
		t.Error("Step was not correctly added to workflow")
	}
}

func TestAddStopStep(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	step, err := twf.addStopStep("stepname", "vmname")
	if err != nil {
		t.Errorf("failed to add stop step to test workflow: %v", err)
	}
	if step.StopInstances == nil {
		t.Fatal("StopInstances step is missing")
	}
	if len(step.StopInstances.Instances) != 1 {
		t.Error("StopInstances step is malformed")
	}
	if step.StopInstances.Instances[0] != "vmname" {
		t.Error("StopInstances step is malformed")
	}
	if stepFromWF, ok := twf.wf.Steps["stop-stepname"]; !ok || step != stepFromWF {
		t.Error("step was not correctly added to workflow")
	}
}

func TestCleanTestWorkflow(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	twf.wf.Project = "test-project"
	twf.CreatesLoadBalancers = true
	_, daisyFake, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/aggregated/instances?alt=json&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Items":{"Instances":{"instances":[{"SelfLink": "projects/test-project/zones/test-zone/instances/test-instance-`+twf.wf.ID()+`", "Zone":"test-zone", "Name": "test-instance-`+twf.wf.ID()+`", "Description": "created by Daisy in workflow \"`+twf.wf.ID()+`\""}]}}}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/test-zone/instances/test-instance-"+twf.wf.ID()+"?alt=json&prettyPrint=false", "test-project") {
			w.WriteHeader(200)
			w.Write([]byte(`{"status":"DONE"}`))
		} else if r.Method == "POST" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/test-zone/operations//wait?alt=json&prettyPrint=false", "test-project") {
			w.WriteHeader(200)
			w.Write([]byte(`{"status":"DONE"}`))
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/%s/forwardingRules?alt=json&pageToken=&prettyPrint=false", "test-project", "test-region") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/regions/test-region/forwardingRules/test-forwarding-rule", "Name": "test-forwarding-rule", "Network": "projects/test-project/global/networks/test-network-`+twf.wf.ID()+`"}]}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/aggregated/disks?alt=json&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"items":{"zones/test-zone":{"disks":[{"SelfLink": "projects/test-project/zones/test-zone/disk/test-disk-`+twf.wf.ID()+`", "Zone":"test-zone", "Name": "test-disk-`+twf.wf.ID()+`", "Description": "created by Daisy in workflow \"`+twf.wf.ID()+`\""}]}}}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/test-zone/disks/test-disk-"+twf.wf.ID()+"?alt=json&prettyPrint=false", "test-project") {
			w.WriteHeader(200)
			w.Write([]byte(`{"status":"DONE"}`))
		} else if r.Method == "POST" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/test-zone/operations//wait?alt=json&prettyPrint=false", "test-project") {
			w.WriteHeader(200)
			w.Write([]byte(`{"status":"DONE"}`))
		} else if r.Method == "POST" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/test-region-a/operations//wait?alt=json&prettyPrint=false", "test-project") {
			w.WriteHeader(200)
			w.Write([]byte(`{"status":"DONE"}`))
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/test-region/forwardingRules/test-forwarding-rule?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/global/networks?alt=json&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/global/networks/test-network-`+twf.wf.ID()+`", "Name": "test-network-`+twf.wf.ID()+`", "Description": "created by Daisy in workflow \"`+twf.wf.ID()+`\""}]}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/global/firewalls?alt=json&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/global/firewalls/test-firewall", "Network": "projects/test-project/global/networks/test-network-`+twf.wf.ID()+`", "Name": "test-firewall", "Description": "created by Daisy in workflow \"`+twf.wf.ID()+`\""}]}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/aggregated/subnetworks?alt=json&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, fmt.Sprintf(`{"items":{"regions/test-region":{"subnetworks":[{"Network": "projects/test-project/global/networks/test-network-%[1]s","SelfLink": "projects/test-project/regions/test-region/subnetworks/test-subnetwork", "Name": "test-subnetwork", "Region": "test-region", "Description": "created by Daisy in workflow \"%[1]s\""}]}}}`, twf.wf.ID()))
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/global/firewalls/test-firewall?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/%s/backendServices?alt=json&pageToken=&prettyPrint=false", "test-project", "test-region") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/regions/testRegion/backendServices/test-backend-service", "Name": "test-backend-service", "Network": "projects/test-project/global/networks/test-network-`+twf.wf.ID()+`"}]}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/global/routes?alt=json&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"items":[{"Name": "test-route", "Network": "projects/test-project/global/networks/test-network-`+twf.wf.ID()+`"}]}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/test-region/backendServices/test-backend-service?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/global/networks/test-network-"+twf.wf.ID()+"?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/%s/subnetworks/test-subnetwork?alt=json&prettyPrint=false", "test-project", "test-region") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/global/routes/test-route?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "POST" && r.URL.String() == fmt.Sprintf("/projects/%s/global/operations//wait?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "POST" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/test-region/operations//wait?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/%s/targetHttpProxies?alt=json&pageToken=&prettyPrint=false", "test-project", "test-region") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/regions/testRegion/targetHttpProxies/test-target-http-proxy", "Name": "test-target-http-proxy", "Network": "projects/test-project/global/networks/test-network"}]}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/%s/networkEndpointGroups?alt=json&pageToken=&prettyPrint=false", "test-project", "test-region") {
			fmt.Fprint(w, fmt.Sprintf(`{"items":[{"SelfLink": "projects/test-project/regions/testRegion/networkEndpointGroups/test-network-endpoint-group-%[1]s", "Name": "test-network-endpoint-group-%[1]s", "Network": "projects/test-project/global/networks/test-network-%[1]s"}]}`, twf.wf.ID()))
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/%s/networkEndpointGroups?alt=json&pageToken=&prettyPrint=false", "test-project", "test-region-a") {
			fmt.Fprint(w, fmt.Sprintf(`{"items":[{"SelfLink": "projects/test-project/zones/test-region-a/networkEndpointGroups/test-network-endpoint-group-%[1]s", "Name": "test-network-endpoint-group-%[1]s", "Network": "projects/test-project/global/networks/test-network-%[1]s"}]}`, twf.wf.ID()))
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/%s/urlMaps?alt=json&pageToken=&prettyPrint=false", "test-project", "test-region") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/regions/testRegion/urlMaps/test-url-map", "Name": "test-url-map", "Network": "projects/test-project/global/networks/test-network", "Subnetwork": "projects/test-project/regions/test-region/subnetworks/test-subnetwork", "DefaultService": "projects/test-project/regions/test-region/backendServices/test-backend-service"}]}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/test-region/urlMaps/test-url-map?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/test-region/networkEndpointGroups/test-network-endpoint-group-%s?alt=json&prettyPrint=false", "test-project", twf.wf.ID()) {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/%s/networkEndpointGroups/test-network-endpoint-group-%s?alt=json&prettyPrint=false", "test-project", "test-region-a", twf.wf.ID()) {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/%s/targetHttpProxies?alt=json&pageToken=&prettyPrint=false", "test-project", "test-region") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/regions/test-region/targetHttpProxies/test-target-http-proxy", "Name": "test-target-http-proxy", "urlMap": "projects/test-project/regions/testRegion/urlMaps/test-url-map"}]}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/test-region/targetHttpProxies/test-target-http-proxy?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/aggregated/forwardingRules?alt=json&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"items":{"forwardingRules":{"forwardingRules":[{"SelfLink": "projects/test-project/regions/test-region/forwardingRules/test-forwarding-rule-`+twf.wf.ID()+`", "Name": "test-forwarding-rule-`+twf.wf.ID()+`", "Region": "test-region"}]}}}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/regions?alt=json&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/regions/test-region"}]}`)
		} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/zones?alt=json&filter=name+eq+test-region-%%5Ba-z%%5D&pageToken=&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"items":[{"SelfLink": "projects/test-project/zones/test-region-a", "Name": "test-region-a"}]}`)
		} else if r.Method == "DELETE" && r.URL.String() == fmt.Sprintf("/projects/%s/regions/test-region/forwardingRules/test-forwarding-rule-"+twf.wf.ID()+"?alt=json&prettyPrint=false", "test-project") {
			fmt.Fprint(w, `{"Status":"DONE"}`)
		} else {
			w.WriteHeader(555)
			fmt.Fprint(w, "URL and Method not recognized:", r.Method, r.URL)
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	twf.Client = daisyFake
	expect := []string{
		"projects/test-project/global/firewalls/test-firewall",
		"projects/test-project/global/networks/test-network-" + twf.wf.ID(),
		"projects/test-project/global/routes/test-route",
		"projects/test-project/regions/test-region/forwardingRules/test-forwarding-rule-" + twf.wf.ID(),
		"projects/test-project/regions/test-region/backendServices/test-backend-service",
		"projects/test-project/regions/test-region/forwardingRules/test-forwarding-rule",
		"projects/test-project/regions/test-region/subnetworks/test-subnetwork",
		"projects/test-project/regions/test-region/networkEndpointGroups/test-network-endpoint-group-" + twf.wf.ID(),
		"projects/test-project/zones/test-region-a/networkEndpointGroups/test-network-endpoint-group-" + twf.wf.ID(),
		"projects/test-project/zones/test-zone/disks/test-disk-" + twf.wf.ID(),
		"projects/test-project/zones/test-zone/instances/test-instance-" + twf.wf.ID(),
	}
	cleaned, errs := cleanTestWorkflow(twf)
	for _, err := range errs {
		t.Errorf("got error from cleanTestWorkflow: %v", err)
	}
	sort.Strings(cleaned)
	sort.Strings(expect)
	cleaned = slices.Compact(cleaned)
	if diff := cmp.Diff(expect, cleaned); diff != "" {
		t.Errorf("cmp.Diff(expect, cleaned) != nil (-want +got):\n%s", diff)
	}
}

func TestWorkflowRegions(t *testing.T) {
	testcases := []struct {
		name    string
		wfZone  string
		gaVMs   []string // per-VM zones for the GA (Instance) struct
		betaVMs []string // per-VM zones for the Beta (InstanceBeta) struct
		want    []string
	}{
		{
			name: "no zones at all",
			want: nil,
		},
		{
			name:   "only workflow zone",
			wfZone: "us-central1-a",
			want:   []string{"us-central1"},
		},
		{
			name:    "mixed zones across VM types",
			wfZone:  "us-central1-a",
			gaVMs:   []string{"", "europe-west4-a"},
			betaVMs: []string{"us-east4-b"},
			want:    []string{"europe-west4", "us-central1", "us-east4"},
		},
		{
			name:   "duplicate zones deduplicated",
			wfZone: "us-central1-a",
			gaVMs:  []string{"us-central1-b", "us-central1-c"},
			want:   []string{"us-central1"},
		},
		{
			name:    "url-form vm zone reduced to region",
			wfZone:  "us-central1-a",
			gaVMs:   []string{"https://www.googleapis.com/compute/v1/projects/p/zones/us-west1-a"},
			betaVMs: []string{"zones/europe-west4-b"},
			want:    []string{"europe-west4", "us-central1", "us-west1"},
		},
		{
			name:   "malformed zone ignored",
			wfZone: "us-central1-a",
			gaVMs:  []string{"nodash", ""},
			want:   []string{"us-central1"},
		},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			twf := NewTestWorkflowForUnitTest("name", "image", "30m")
			twf.wf.Zone = tc.wfZone
			if len(tc.gaVMs) > 0 {
				step, err := twf.wf.NewStep("create-vms")
				if err != nil {
					t.Fatal(err)
				}
				step.CreateInstances = &daisy.CreateInstances{}
				for i, z := range tc.gaVMs {
					step.CreateInstances.Instances = append(step.CreateInstances.Instances, &daisy.Instance{
						Instance: compute.Instance{Name: fmt.Sprintf("ga-%d", i), Zone: z},
					})
				}
			}
			if len(tc.betaVMs) > 0 {
				step, err := twf.wf.NewStep("create-vms-beta")
				if err != nil {
					t.Fatal(err)
				}
				step.CreateInstances = &daisy.CreateInstances{}
				for i, z := range tc.betaVMs {
					step.CreateInstances.InstancesBeta = append(step.CreateInstances.InstancesBeta, &daisy.InstanceBeta{
						Instance: computeBeta.Instance{Name: fmt.Sprintf("beta-%d", i), Zone: z},
					})
				}
			}
			got := workflowRegions(twf)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("workflowRegions mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestCleanTestWorkflowSkipsLBWhenNotMarked verifies that cleanTestWorkflow
// makes no requests to load-balancer endpoints when the workflow doesn't set
// CreatesLoadBalancers.
func TestCleanTestWorkflowSkipsLBWhenNotMarked(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	twf.wf.Project = "test-project"
	twf.wf.Zone = "us-central1-a"
	var lbCall string
	_, daisyFake, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Any request that touches LB endpoints is a regression — flag and
		// answer with a 555 so the call surfaces as an error too.
		if strings.Contains(r.URL.Path, "forwardingRules") ||
			strings.Contains(r.URL.Path, "backendServices") ||
			strings.Contains(r.URL.Path, "targetHttpProxies") ||
			strings.Contains(r.URL.Path, "urlMaps") ||
			strings.Contains(r.URL.Path, "networkEndpointGroups") ||
			strings.Contains(r.URL.Path, "healthChecks") {
			lbCall = r.URL.String()
			w.WriteHeader(555)
			return
		}
		// Empty responses for the other Clean* phases (instances, disks,
		// networks, firewalls, subnetworks, routes).
		switch {
		case r.URL.Path == "/projects/test-project/aggregated/instances":
			fmt.Fprint(w, `{"Items":{}}`)
		case r.URL.Path == "/projects/test-project/aggregated/disks":
			fmt.Fprint(w, `{"items":{}}`)
		case r.URL.Path == "/projects/test-project/global/networks":
			fmt.Fprint(w, `{"items":[]}`)
		case r.URL.Path == "/projects/test-project/global/firewalls":
			fmt.Fprint(w, `{"items":[]}`)
		case r.URL.Path == "/projects/test-project/aggregated/subnetworks":
			fmt.Fprint(w, `{"items":{}}`)
		case r.URL.Path == "/projects/test-project/global/routes":
			fmt.Fprint(w, `{"items":[]}`)
		default:
			w.WriteHeader(555)
			fmt.Fprintln(w, "URL and Method not recognized:", r.Method, r.URL)
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	twf.Client = daisyFake
	if twf.CreatesLoadBalancers {
		t.Fatalf("CreatesLoadBalancers default must be false; got true")
	}
	_, errs := cleanTestWorkflow(twf)
	for _, err := range errs {
		t.Errorf("cleanTestWorkflow returned error: %v", err)
	}
	if lbCall != "" {
		t.Errorf("expected no LB endpoint requests, but got: %s", lbCall)
	}
}

func TestAddWaitStep(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	step, err := twf.addWaitStep("stepname", "vmname")
	if err != nil {
		t.Errorf("failed to add wait step to test workflow: %v", err)
	}
	if step.WaitForInstancesSignal == nil {
		t.Fatal("WaitForInstancesSignal step is missing")
	}
	instancesSignal := []*daisy.InstanceSignal(*step.WaitForInstancesSignal)
	if len(instancesSignal) != 1 {
		t.Error("waitInstances step is malformed")
	}
	if instancesSignal[0].Name != "vmname" {
		t.Error("waitInstances step is malformed")
	}
	if instancesSignal[0].SerialOutput.SuccessMatch != successMatch {
		t.Error("waitInstances step is malformed")
	}
	if instancesSignal[0].Stopped {
		t.Error("waitInstances step is malformed")
	}
	guestAttributeSignal := instancesSignal[0].GuestAttribute
	if guestAttributeSignal == nil {
		t.Fatal("no guest attribute wait field was set for wait step")
	}
	if guestAttributeSignal.Namespace != utils.GuestAttributeTestNamespace {
		t.Errorf("wrong guest attribute namespace: got %s, expected %s", guestAttributeSignal.Namespace, utils.GuestAttributeTestNamespace)
	}
	if guestAttributeSignal.KeyName != utils.GuestAttributeTestKey {
		t.Errorf("wrong guest attribute namespace: got %s, expected %s", guestAttributeSignal.KeyName, utils.GuestAttributeTestKey)
	}
	if stepFromWF, ok := twf.wf.Steps["wait-stepname"]; !ok || step != stepFromWF {
		t.Error("step was not correctly added to workflow")
	}
}

// This tests that in the special case where the test reboots and we need results
// from the second boot, the instance signal for the step is correct.
func TestAddWaitRebootGAStep(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	step, err := twf.addWaitRebootGAStep("stepname", "vmname")
	if err != nil {
		t.Errorf("failed to add wait step to test workflow: %v", err)
	}
	if step.WaitForInstancesSignal == nil {
		t.Fatal("WaitForInstancesSignal step is missing")
	}
	instancesSignal := []*daisy.InstanceSignal(*step.WaitForInstancesSignal)
	if len(instancesSignal) != 1 {
		t.Error("waitInstances step is malformed")
	}
	if instancesSignal[0].Name != "vmname" {
		t.Error("waitInstances step is malformed")
	}
	if instancesSignal[0].SerialOutput.SuccessMatch != successMatch {
		t.Error("waitInstances step is malformed")
	}
	if instancesSignal[0].Stopped {
		t.Error("waitInstances step is malformed")
	}
	guestAttributeSignal := instancesSignal[0].GuestAttribute
	if guestAttributeSignal == nil {
		t.Fatal("no guest attribute wait field was set for wait step")
	}
	if guestAttributeSignal.Namespace != utils.GuestAttributeTestNamespace {
		t.Errorf("wrong guest attribute namespace: got %s, expected %s", guestAttributeSignal.Namespace, utils.GuestAttributeTestNamespace)
	}
	if guestAttributeSignal.KeyName != utils.FirstBootGAKey {
		t.Errorf("wrong guest attribute namespace: got %s, expected %s", guestAttributeSignal.KeyName, utils.FirstBootGAKey)
	}
	if stepFromWF, ok := twf.wf.Steps["wait-stepname"]; !ok || step != stepFromWF {
		t.Error("step was not correctly added to workflow")
	}
}

func TestAddWaitStoppedStep(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	step, err := twf.addWaitStoppedStep("stepname", "vmname")
	if err != nil {
		t.Errorf("failed to add wait step to test workflow: %v", err)
	}
	if step.WaitForInstancesSignal == nil {
		t.Fatal("WaitForInstancesSignal step is missing")
	}
	instancesSignal := []*daisy.InstanceSignal(*step.WaitForInstancesSignal)
	if len(instancesSignal) != 1 {
		t.Error("waitInstances step is malformed")
	}
	if instancesSignal[0].Name != "vmname" {
		t.Error("waitInstances step is malformed")
	}
	if instancesSignal[0].SerialOutput != nil {
		t.Error("waitInstances step is malformed")
	}
	if !instancesSignal[0].Stopped {
		t.Error("waitInstances step is malformed")
	}
	if stepFromWF, ok := twf.wf.Steps["wait-stopped-stepname"]; !ok || step != stepFromWF {
		t.Error("step was not correctly added to workflow")
	}
}

func TestAppendCreateDisksStep(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	step, err := twf.appendCreateDisksStep(&compute.Disk{Name: "diskname"})
	if err != nil {
		t.Errorf("failed to add wait step to test workflow: %v", err)
	}
	if step.CreateDisks == nil {
		t.Fatal("CreateDisks step is missing")
	}
	disks := []*daisy.Disk(*step.CreateDisks)
	if len(disks) != 1 {
		t.Error("CreateDisks step is malformed")
	}
	if disks[0].Name != "diskname" {
		t.Error("CreateDisks step is malformed")
	}
	if disks[0].SourceImage != "image" {
		t.Error("CreateDisks step is malformed")
	}
	stepFromWF, ok := twf.wf.Steps["create-disks"]
	if !ok || step != stepFromWF {
		t.Error("step was not correctly added to workflow")
	}
	step2, err := twf.appendCreateMountDisksStep(&compute.Disk{Name: "diskname2", Type: HyperdiskExtreme, SizeGb: 100})
	if err != nil {
		t.Fatalf("failed to add wait step to test workflow: %v", err)
	}
	if step2 != stepFromWF {
		t.Fatal("CreateDisks step was not appended")
	}
	disks = []*daisy.Disk(*step2.CreateDisks)
	if len(disks) != 2 {
		t.Fatal("CreateDisks step was not appended")
	}
	if disks[1].Name != "diskname2" {
		t.Error("CreateDisks step is malformed")
	}
}

func TestAppendCreateVMStep(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	if _, ok := twf.wf.Steps["create-disks"]; ok {
		t.Fatal("create-disks step already exists")
	}
	reservationAffinity := &compute.ReservationAffinity{ConsumeReservationType: "ANY_RESERVATION"}
	twf.ReservationAffinity = reservationAffinity
	daisyInst := &daisy.Instance{}
	daisyInst.Hostname = ""
	step, _, err := twf.appendCreateVMStep([]*compute.Disk{{Name: "vmname"}}, daisyInst)
	if err != nil {
		t.Errorf("failed to add wait step to test workflow: %v", err)
	}
	if step.CreateInstances == nil {
		t.Fatal("CreateDisks step is missing")
	}
	instances := step.CreateInstances.Instances
	if len(instances) != 1 {
		t.Error("CreateInstances step is malformed")
	}
	if instances[0].Name != "vmname" {
		t.Error("CreateInstances step is malformed")
	}
	stepFromWF, ok := twf.wf.Steps["create-vms"]
	if !ok || step != stepFromWF {
		t.Error("step was not correctly added to workflow")
	}
	daisyInst2 := &daisy.Instance{}
	daisyInst2.Hostname = ""
	step2, _, err := twf.appendCreateVMStep([]*compute.Disk{{Name: "vmname2"}}, daisyInst2)
	if err != nil {
		t.Fatalf("failed to add wait step to test workflow: %v", err)
	}
	if step2 != stepFromWF {
		t.Fatal("CreateDisks step was not appended")
	}
	instances = step.CreateInstances.Instances
	if len(instances) != 2 {
		t.Fatal("CreateDisks step was not appended")
	}
	if instances[1].Name != "vmname2" {
		t.Error("CreateInstances step is malformed")
	}
	if diff := cmp.Diff(instances[1].ReservationAffinity, reservationAffinity); diff != "" {
		t.Errorf("cmp.Diff(instances[1].ReservationAffinity, reservationAffinity) != nil (-want +got):\n%s", diff)
	}
}

func TestAppendCreateVMStepBeta(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	if _, ok := twf.wf.Steps["create-disks"]; ok {
		t.Fatal("create-disks step already exists")
	}
	reservationAffinity := &computeBeta.ReservationAffinity{ConsumeReservationType: "ANY_RESERVATION"}
	twf.ReservationAffinityBeta = reservationAffinity
	daisyInst := &daisy.InstanceBeta{}
	daisyInst.Hostname = ""
	step, _, err := twf.appendCreateVMStepBeta([]*compute.Disk{{Name: "vmname"}}, daisyInst)
	if err != nil {
		t.Errorf("failed to add wait step to test workflow: %v", err)
	}
	if step.CreateInstances == nil {
		t.Fatal("CreateDisks step is missing")
	}
	instances := step.CreateInstances.InstancesBeta
	if len(instances) != 1 {
		t.Error("CreateInstances step is malformed")
	}
	if instances[0].Name != "vmname" {
		t.Error("CreateInstances step is malformed")
	}
	stepFromWF, ok := twf.wf.Steps["create-vms"]
	if !ok || step != stepFromWF {
		t.Error("step was not correctly added to workflow")
	}
	daisyInst2 := &daisy.InstanceBeta{}
	daisyInst2.Hostname = ""
	step2, _, err := twf.appendCreateVMStepBeta([]*compute.Disk{{Name: "vmname2"}}, daisyInst2)
	if err != nil {
		t.Fatalf("failed to add wait step to test workflow: %v", err)
	}
	if step2 != stepFromWF {
		t.Fatal("CreateDisks step was not appended")
	}
	instances = step.CreateInstances.InstancesBeta
	if len(instances) != 2 {
		t.Fatal("CreateDisks step was not appended")
	}
	if instances[1].Name != "vmname2" {
		t.Error("CreateInstances step is malformed")
	}
	if diff := cmp.Diff(instances[1].ReservationAffinity, reservationAffinity); diff != "" {
		t.Errorf("cmp.Diff(instances[1].ReservationAffinity, reservationAffinity) != nil (-want +got):\n%s", diff)
	}
}

func TestAppendCreateVMStepMultipleDisks(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	if _, ok := twf.wf.Steps["create-disks"]; ok {
		t.Fatal("create-disks step already exists")
	}
	daisyInst := &daisy.Instance{}
	daisyInst.Hostname = ""
	daisyInst.MachineType = "n1-standard-1"
	step, instanceFromStep, err := twf.appendCreateVMStep([]*compute.Disk{
		{Name: "vmname"}, {Name: "mountdiskname", Type: PdBalanced}}, daisyInst)
	if err != nil {
		t.Errorf("failed to add wait step to test workflow: %v", err)
	}
	if step.CreateInstances == nil {
		t.Fatal("CreateDisks step is missing")
	}
	instances := step.CreateInstances.Instances
	if len(instances) != 1 {
		t.Error("CreateInstances step is malformed")
	}
	if instances[0].Name != "vmname" {
		t.Error("CreateInstances step is malformed")
	}
	if len(instanceFromStep.Disks) != 2 {
		t.Error("CreateInstances step failed to create multiple disks properly")
	}
	stepFromWF, ok := twf.wf.Steps["create-vms"]
	if !ok || step != stepFromWF {
		t.Error("step was not correctly added to workflow")
	}
}

func TestAppendCreateVMStepCustomHostname(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if twf.wf == nil {
		t.Fatal("test workflow is malformed")
	}
	if _, ok := twf.wf.Steps["create-disks"]; ok {
		t.Fatal("create-disks step already exists")
	}
	daisyInst := &daisy.Instance{}
	daisyInst.Hostname = "vmname.example.com"
	step, _, err := twf.appendCreateVMStep([]*compute.Disk{{Name: "vmname"}}, daisyInst)
	if err != nil {
		t.Errorf("failed to add wait step to test workflow: %v", err)
	}
	if step.CreateInstances == nil {
		t.Fatal("CreateDisks step is missing")
	}
	instances := step.CreateInstances.Instances
	if len(instances) != 1 {
		t.Error("CreateInstances step is malformed")
	}
	if instances[0].Name != "vmname" {
		t.Error("CreateInstances step is malformed")
	}
	if instances[0].Hostname != "vmname.example.com" {
		t.Error("CreateInstances step is malformed")
	}
}

func TestNewTestWorkflow(t *testing.T) {
	testcases := []struct {
		name                        string
		wantDaisyName               string
		arch                        string
		image                       string
		imagename                   string
		project                     string
		zone                        string
		x86Shape                    string
		arm64Shape                  string
		timeout                     string
		expectedMachineType         string
		testExcludeFilter           string
		useReservations             bool
		reservationURLs             []string
		wantReservationAffinity     *compute.ReservationAffinity
		wantReservationAffinityBeta *computeBeta.ReservationAffinity
		wantAcceleratorType         string
		acceleratorCount            int64
		wantAcceleratorCount        int64
	}{
		{
			name:                "arm",
			wantDaisyName:       "arm",
			arch:                "ARM64",
			image:               "projects/fake-cloud/global/images/fakeos-v1",
			imagename:           "fakeos-v1",
			project:             "gcp-guest",
			zone:                "us-central1-a",
			x86Shape:            "n1-stanard-1",
			arm64Shape:          "t2a-standard-1",
			timeout:             "30m",
			expectedMachineType: "t2a-standard-1",
			testExcludeFilter:   "",
		},
		{
			name:                "x86",
			wantDaisyName:       "x86",
			arch:                "X86_64",
			image:               "projects/fake-cloud/global/images/family/fakeos",
			imagename:           "fakeos",
			project:             "gcp-guest",
			zone:                "us-central1-a",
			x86Shape:            "n1-standard-1",
			arm64Shape:          "t2a-standard-1",
			timeout:             "20m",
			expectedMachineType: "n1-standard-1",
			testExcludeFilter:   "",
		},
		{
			name:                "unspecified arch",
			wantDaisyName:       "unspecified arch",
			arch:                "",
			image:               "projects/fake-cloud/global/images/family/fakeos",
			imagename:           "fakeos",
			project:             "gcp-guest",
			zone:                "us-central1-a",
			x86Shape:            "n1-standard-1",
			arm64Shape:          "t2a-standard-1",
			timeout:             "20m",
			expectedMachineType: "n1-standard-1",
			testExcludeFilter:   "TestSSH",
		},
		{
			name:                        "any_reservation",
			wantDaisyName:               "any-reservation",
			arch:                        "X86_64",
			image:                       "projects/fake-cloud/global/images/family/fakeos",
			imagename:                   "fakeos",
			project:                     "gcp-guest",
			zone:                        "us-central1-a",
			x86Shape:                    "n1-standard-1",
			arm64Shape:                  "t2a-standard-1",
			timeout:                     "20m",
			expectedMachineType:         "n1-standard-1",
			testExcludeFilter:           "",
			useReservations:             true,
			wantReservationAffinity:     &compute.ReservationAffinity{ConsumeReservationType: "ANY_RESERVATION"},
			wantReservationAffinityBeta: &computeBeta.ReservationAffinity{ConsumeReservationType: "ANY_RESERVATION"},
			wantAcceleratorType:         "n2-h200-141gb",
			acceleratorCount:            2,
			wantAcceleratorCount:        2,
		},
		{
			name:                 "accelerator_type_default_count",
			wantDaisyName:        "accelerator-type-default-count",
			arch:                 "X86_64",
			image:                "projects/fake-cloud/global/images/family/fakeos",
			imagename:            "fakeos",
			project:              "gcp-guest",
			zone:                 "us-central1-a",
			x86Shape:             "n1-standard-1",
			arm64Shape:           "t2a-standard-1",
			timeout:              "20m",
			expectedMachineType:  "n1-standard-1",
			testExcludeFilter:    "",
			wantAcceleratorType:  "nvidia-tesla-t4",
			wantAcceleratorCount: 0,
		},
		{
			name:                        "specific_reservation",
			wantDaisyName:               "specific-reservation",
			arch:                        "X86_64",
			image:                       "projects/fake-cloud/global/images/family/fakeos",
			imagename:                   "fakeos",
			project:                     "gcp-guest",
			zone:                        "us-central1-a",
			x86Shape:                    "n1-standard-1",
			arm64Shape:                  "t2a-standard-1",
			timeout:                     "20m",
			expectedMachineType:         "n1-standard-1",
			testExcludeFilter:           "",
			useReservations:             true,
			reservationURLs:             []string{"fake-reservation"},
			wantReservationAffinity:     &compute.ReservationAffinity{ConsumeReservationType: "SPECIFIC_RESERVATION", Values: []string{"fake-reservation"}, Key: "compute.googleapis.com/reservation-name"},
			wantReservationAffinityBeta: &computeBeta.ReservationAffinity{ConsumeReservationType: "SPECIFIC_RESERVATION", Values: []string{"fake-reservation"}, Key: "compute.googleapis.com/reservation-name"},
		},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			srv, client, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s?alt=json&prettyPrint=false", tc.project) {
					fmt.Fprintf(w, `{"Name":"%s"}`, tc.project)
				} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/%s?alt=json&prettyPrint=false", tc.project, tc.zone) {
					fmt.Fprintf(w, `{"Name":"%s"}`, tc.zone)
				} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/%s/machineTypes/%s?alt=json&prettyPrint=false", tc.project, tc.zone, tc.x86Shape) {
					fmt.Fprintf(w, `{"Name":"%s"}`, tc.x86Shape)
				} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/projects/%s/zones/%s/machineTypes/%s?alt=json&prettyPrint=false", tc.project, tc.zone, tc.arm64Shape) {
					fmt.Fprintf(w, `{"Name":"%s"}`, tc.arm64Shape)
				} else if r.Method == "GET" && r.URL.String() == fmt.Sprintf("/%s?alt=json&prettyPrint=false", tc.image) {
					fmt.Fprintf(w, `{"Name":"%s", "Architecture":"%s"}`, tc.imagename, tc.arch)
				} else {
					w.WriteHeader(500)
					fmt.Fprintln(w, "URL and Method not recognized:", r.Method, r.URL)
				}
			}))
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			twf, err := NewTestWorkflow(&TestWorkflowOpts{
				Client:           client,
				Name:             tc.name,
				Image:            tc.image,
				Timeout:          tc.timeout,
				Project:          tc.project,
				Zone:             tc.zone,
				ExcludeFilter:    tc.testExcludeFilter,
				X86Shape:         tc.x86Shape,
				ARM64Shape:       tc.arm64Shape,
				UseReservations:  tc.useReservations,
				ReservationURLs:  tc.reservationURLs,
				AcceleratorType:  tc.wantAcceleratorType,
				AcceleratorCount: tc.acceleratorCount,
			}, nil)
			if err != nil {
				t.Fatalf("NewTestWorkflow() failed: %v want nil", err)
			}
			if twf.Name != tc.name {
				t.Errorf("NewTestWorkflow() workflow name = %s, want %s", twf.Name, tc.name)
			}
			if twf.wf.Name != tc.wantDaisyName {
				t.Errorf("NewTestWorkflow() daisy workflow name = %v, want %v", twf.wf.Name, tc.wantDaisyName)
			}
			if twf.Image.Architecture != tc.arch {
				t.Errorf("NewTestWorkflow() image architecture = %s, want %s", twf.Image.Architecture, tc.arch)
			}
			if twf.Image.Name != tc.imagename {
				t.Errorf("NewTestWorkflow() image name = %s, want %s", twf.Image.Name, tc.imagename)
			}
			if twf.ImageURL != tc.image {
				t.Errorf("twf.ImageURL = %s, want %s", twf.ImageURL, tc.image)
			}
			if twf.testExcludeFilter != tc.testExcludeFilter {
				t.Errorf("NewTestWorkflow() ExcludeFilter = %s, want %s", twf.testExcludeFilter, tc.testExcludeFilter)
			}
			if twf.Project.Name != tc.project {
				t.Errorf("NewTestWorkflow() project name = %s, want %s", twf.Project.Name, tc.project)
			}
			if twf.Zone.Name != tc.zone {
				t.Errorf("NewTestWorkflow() zone name = %s, want %s", twf.Zone.Name, tc.zone)
			}
			if twf.MachineType.Name != tc.expectedMachineType {
				t.Errorf("NewTestWorkflow() machine type = %q, want %q", twf.MachineType.Name, tc.expectedMachineType)
			}
			if twf.wf.DefaultTimeout != tc.timeout {
				t.Errorf("NewTestWorkflow() workflow timeout = %v, want %v", twf.wf.DefaultTimeout, tc.timeout)
			}
			if len(twf.wf.Steps) > 0 {
				t.Errorf("NewTestWorkflow() workflow has initial steps: %v", twf.wf.Steps)
			}
			if diff := cmp.Diff(twf.ReservationAffinity, tc.wantReservationAffinity); diff != "" {
				t.Errorf("cmp.Diff(twf.ReservationAffinity, tc.wantReservationAffinity) != nil (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(twf.ReservationAffinityBeta, tc.wantReservationAffinityBeta); diff != "" {
				t.Errorf("cmp.Diff(twf.ReservationAffinityBeta, tc.wantReservationAffinityBeta) != nil (-want +got):\n%s", diff)
			}
			if twf.AcceleratorType != tc.wantAcceleratorType {
				t.Errorf("NewTestWorkflow() accelerator type = %s, want %s", twf.AcceleratorType, tc.wantAcceleratorType)
			}
			if twf.AcceleratorCount != tc.wantAcceleratorCount {
				t.Errorf("NewTestWorkflow() accelerator count = %d, want %d", twf.AcceleratorCount, tc.wantAcceleratorCount)
			}
		})
	}
}

func TestNewTestWorkflowV1ImageLookupError(t *testing.T) {
	wantErr := errors.New("v1 image lookup failed")
	tests := []struct {
		name  string
		image string
	}{
		{
			name:  "image_family",
			image: "projects/fake-cloud/global/images/family/fakeos",
		},
		{
			name:  "image_name",
			image: "projects/fake-cloud/global/images/fakeos-v1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, client, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					w.WriteHeader(http.StatusMethodNotAllowed)
					fmt.Fprintln(w, "Method not recognized:", r.Method, r.URL)
					return
				}
				switch r.URL.String() {
				case "/projects/fake-project?alt=json&prettyPrint=false":
					fmt.Fprint(w, `{"Name":"fake-project"}`)
				case "/projects/fake-project/zones/us-central1-a?alt=json&prettyPrint=false":
					fmt.Fprint(w, `{"Name":"us-central1-a"}`)
				case fmt.Sprintf("/%s?alt=json&prettyPrint=false", tc.image):
					// Simulate Beta image lookup succeeding after the v1 lookup fails.
					fmt.Fprint(w, `{"Name":"fakeos","Architecture":"X86_64"}`)
				default:
					w.WriteHeader(http.StatusInternalServerError)
					fmt.Fprintln(w, "URL and Method not recognized:", r.Method, r.URL)
				}
			}))
			if err != nil {
				t.Fatalf("daisycompute.NewTestClient() failed: %v", err)
			}
			defer srv.Close()

			client.GetImageFromFamilyFn = func(project, family string) (*compute.Image, error) {
				return nil, wantErr
			}
			client.GetImageFn = func(project, name string) (*compute.Image, error) {
				return nil, wantErr
			}

			opts := &TestWorkflowOpts{
				Client:     client,
				Name:       tc.name,
				Image:      tc.image,
				Timeout:    "20m",
				Project:    "fake-project",
				Zone:       "us-central1-a",
				X86Shape:   "n1-standard-1",
				ARM64Shape: "t2a-standard-1",
			}
			got, err := NewTestWorkflow(opts, nil)
			if !errors.Is(err, wantErr) {
				t.Errorf("NewTestWorkflow(image=%q) err = %v, want %v", tc.image, err, wantErr)
			}
			if got != nil {
				t.Errorf("NewTestWorkflow(image=%q) = %v, want nil", tc.image, got)
			}
		})
	}
}

func TestGetLastStepForVM(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	if _, err := twf.CreateTestVM("vm"); err != nil {
		t.Errorf("failed to create test vm: %v", err)
	}
	step, err := twf.getLastStepForVM("vm")
	if err != nil {
		t.Errorf("failed to get last step for vm: %v", err)
	}
	if step.WaitForInstancesSignal == nil {
		t.Error("not wait step")
	}
	if twf.wf.Steps["wait-vm"] != step {
		t.Error("not wait-vm step")
	}
}

func TestGetLastStepForVMWhenReboot(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	tvm, err := twf.CreateTestVM("vm")
	if err != nil {
		t.Errorf("failed to create test vm: %v", err)
	}
	if err := tvm.Reboot(); err != nil {
		t.Errorf("failed to reboot: %v", err)
	}
	step, err := twf.getLastStepForVM("vm")
	if err != nil {
		t.Errorf("failed to get last step for vm: %v", err)
	}
	if step.WaitForInstancesSignal == nil {
		t.Error("not wait step")
	}
	if twf.wf.Steps["wait-started-vm-1"] != step {
		t.Error("not wait-started-vm-1 step")
	}
}

func TestGetLastStepForVMWhenMultipleReboot(t *testing.T) {
	twf := NewTestWorkflowForUnitTest("name", "image", "30m")
	tvm, err := twf.CreateTestVM("vm")
	if err != nil {
		t.Errorf("failed to create test vm: %v", err)
	}
	if err := tvm.Reboot(); err != nil {
		t.Errorf("failed to reboot: %v", err)
	}
	if err := tvm.Reboot(); err != nil {
		t.Errorf("failed to reboot: %v", err)
	}
	step, err := twf.getLastStepForVM("vm")
	if err != nil {
		t.Errorf("failed to get last step for vm: %v", err)
	}
	if step.WaitForInstancesSignal == nil {
		t.Error("not wait step")
	}
	if twf.wf.Steps["wait-started-vm-2"] != step {
		t.Error("not wait-started-vm-2 step")
	}
}

func TestMetrics(t *testing.T) {
	total := 20
	metrics := newTestMetrics(total)

	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer metrics.done()
			metrics.started()
		}()
	}
	wg.Wait()

	if metrics.finished != metrics.total {
		t.Errorf("finished %d, want %d", metrics.finished, metrics.total)
	}
}

func TestIsStockoutError(t *testing.T) {
	testcases := []struct {
		err  error
		want bool
	}{
		{
			err:  nil,
			want: false,
		},
		{
			err:  fmt.Errorf("some standard error"),
			want: false,
		},
		{
			err:  fmt.Errorf("error code: ZONE_RESOURCE_POOL_EXHAUSTED, some message"),
			want: true,
		},
		{
			err:  fmt.Errorf("error code: ZONE_RESOURCE_POOL_EXHAUSTED_WITH_DETAILS, some message"),
			want: true,
		},
		{
			err:  fmt.Errorf("error code: INSUFFICIENT_CAPACITY, some message"),
			want: true,
		},
		{
			err:  fmt.Errorf("error code: QUOTA_EXCEEDED, some message"),
			want: true,
		},
	}
	for _, tc := range testcases {
		got := isStockoutOrQuotaError(tc.err)
		if got != tc.want {
			t.Errorf("isStockoutError(%v) = %t, want %t", tc.err, got, tc.want)
		}
	}
}

func TestRecreateTestWorkflow(t *testing.T) {
	srv, client, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.String() == "/projects/fake-project?alt=json&prettyPrint=false" {
			fmt.Fprint(w, `{"Name":"fake-project"}`)
		} else if r.Method == "GET" && r.URL.String() == "/projects/fake-project/zones/us-central1-a?alt=json&prettyPrint=false" {
			fmt.Fprint(w, `{"Name":"us-central1-a"}`)
		} else if r.Method == "GET" && r.URL.String() == "/projects/fake-project/zones/us-central1-b?alt=json&prettyPrint=false" {
			fmt.Fprint(w, `{"Name":"us-central1-b"}`)
		} else if r.Method == "GET" && r.URL.String() == "/projects/fake-project/zones/us-central1-a/machineTypes/n1-standard-1?alt=json&prettyPrint=false" {
			fmt.Fprint(w, `{"Name":"n1-standard-1"}`)
		} else if r.Method == "GET" && r.URL.String() == "/projects/fake-project/zones/us-central1-b/machineTypes/n1-standard-1?alt=json&prettyPrint=false" {
			fmt.Fprint(w, `{"Name":"n1-standard-1"}`)
		} else if r.Method == "GET" && r.URL.String() == "/projects/fake-cloud/global/images/fakeos?alt=json&prettyPrint=false" {
			fmt.Fprint(w, `{"Name":"fakeos", "Architecture":"X86_64"}`)
		} else {
			w.WriteHeader(500)
			fmt.Fprintln(w, "URL and Method not recognized:", r.Method, r.URL)
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	opts := TestWorkflowOpts{
		Client:   client,
		Name:     "test-recreate",
		Image:    "projects/fake-cloud/global/images/fakeos",
		Timeout:  "20m",
		Project:  "fake-project",
		Zone:     "us-central1-a",
		X86Shape: "n1-standard-1",
	}

	setupFunc := func(w *TestWorkflow) error {
		return nil
	}
	twf, err := NewTestWorkflow(&opts, setupFunc)
	if err != nil {
		t.Fatalf("failed to create initial test workflow: %v", err)
	}

	recreated, err := recreateTestWorkflow(twf, "us-central1-b")
	if err != nil {
		t.Fatalf("recreateTestWorkflow failed: %v", err)
	}

	if recreated.Zone.Name != "us-central1-b" {
		t.Errorf("recreated zone name = %q, want %q", recreated.Zone.Name, "us-central1-b")
	}
	if recreated.opts.Zone != "us-central1-b" {
		t.Errorf("recreated opts.Zone = %q, want %q", recreated.opts.Zone, "us-central1-b")
	}
	if recreated.Name != twf.Name {
		t.Errorf("recreated name = %q, want %q", recreated.Name, twf.Name)
	}
}

func TestFinalizeWorkflowsExternalIP(t *testing.T) {
	testCases := []struct {
		name       string
		externalIP string
		isBeta     bool
		validate   func(t *testing.T, step *daisy.Step)
	}{
		{
			name:       "none_v1",
			externalIP: "none",
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.Instances[0]
				if inst.Instance.NetworkInterfaces == nil || len(inst.Instance.NetworkInterfaces) == 0 {
					t.Fatal("NetworkInterfaces not initialized")
				}
				if len(inst.Instance.NetworkInterfaces[0].AccessConfigs) != 0 {
					t.Errorf("expected 0 AccessConfigs for none, got %d", len(inst.Instance.NetworkInterfaces[0].AccessConfigs))
				}
			},
		},
		{
			name:       "none_beta",
			externalIP: "none",
			isBeta:     true,
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.InstancesBeta[0]
				if inst.Instance.NetworkInterfaces == nil || len(inst.Instance.NetworkInterfaces) == 0 {
					t.Fatal("NetworkInterfaces not initialized")
				}
				if len(inst.Instance.NetworkInterfaces[0].AccessConfigs) != 0 {
					t.Errorf("expected 0 AccessConfigs for none, got %d", len(inst.Instance.NetworkInterfaces[0].AccessConfigs))
				}
			},
		},
		{
			name:       "ephemeral_v1",
			externalIP: "ephemeral",
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.Instances[0]
				if inst.Instance.NetworkInterfaces == nil || len(inst.Instance.NetworkInterfaces) == 0 {
					t.Fatal("NetworkInterfaces not initialized")
				}
				nic := inst.Instance.NetworkInterfaces[0]
				if len(nic.AccessConfigs) != 1 {
					t.Fatalf("expected 1 AccessConfig, got %d", len(nic.AccessConfigs))
				}
				if nic.AccessConfigs[0].NatIP != "" {
					t.Errorf("expected empty NatIP for ephemeral, got %q", nic.AccessConfigs[0].NatIP)
				}
			},
		},
		{
			name:       "empty_externalIP_v1",
			externalIP: "",
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.Instances[0]
				if inst.Instance.NetworkInterfaces != nil && len(inst.Instance.NetworkInterfaces) > 0 {
					t.Errorf("expected NetworkInterfaces to be nil or empty for empty externalIP, got %v", inst.Instance.NetworkInterfaces)
				}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			twf := NewTestWorkflowForUnitTest(tc.name, "image", "30m")
			twf.opts = &TestWorkflowOpts{ExternalIP: tc.externalIP}

			step := &daisy.Step{
				CreateInstances: &daisy.CreateInstances{},
			}

			if tc.isBeta {
				step.CreateInstances.InstancesBeta = []*daisy.InstanceBeta{
					{
						Instance: computeBeta.Instance{Name: "vm1"},
					},
				}
			} else {
				step.CreateInstances.Instances = []*daisy.Instance{
					{
						Instance: compute.Instance{Name: "vm1"},
					},
				}
			}

			twf.wf.Steps = map[string]*daisy.Step{"create-vms": step}

			err := finalizeWorkflows(context.Background(), []*TestWorkflow{twf}, "gs://bucket", "/tmp")
			if err != nil {
				t.Fatalf("finalizeWorkflows failed: %v", err)
			}

			tc.validate(t, step)
		})
	}
}

func TestFinalizeWorkflowsNetwork(t *testing.T) {
	testCases := []struct {
		name             string
		network          string
		subnetwork       string
		isBeta           bool
		existingNICs     []*compute.NetworkInterface
		existingNICsBeta []*computeBeta.NetworkInterface
		validate         func(t *testing.T, step *daisy.Step)
	}{
		{
			name:    "custom_network_v1",
			network: "global/networks/custom-net",
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.Instances[0]
				if len(inst.Instance.NetworkInterfaces) != 1 {
					t.Fatalf("expected 1 NetworkInterface, got %d", len(inst.Instance.NetworkInterfaces))
				}
				if inst.Instance.NetworkInterfaces[0].Network != "global/networks/custom-net" {
					t.Errorf("expected Network to be %q, got %q", "global/networks/custom-net", inst.Instance.NetworkInterfaces[0].Network)
				}
			},
		},
		{
			name:       "custom_subnetwork_v1",
			subnetwork: "regions/us-central1/subnetworks/custom-subnet",
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.Instances[0]
				if len(inst.Instance.NetworkInterfaces) != 1 {
					t.Fatalf("expected 1 NetworkInterface, got %d", len(inst.Instance.NetworkInterfaces))
				}
				if inst.Instance.NetworkInterfaces[0].Subnetwork != "regions/us-central1/subnetworks/custom-subnet" {
					t.Errorf("expected Subnetwork to be %q, got %q", "regions/us-central1/subnetworks/custom-subnet", inst.Instance.NetworkInterfaces[0].Subnetwork)
				}
			},
		},
		{
			name:       "custom_both_v1",
			network:    "global/networks/custom-net",
			subnetwork: "regions/us-central1/subnetworks/custom-subnet",
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.Instances[0]
				nic := inst.Instance.NetworkInterfaces[0]
				if nic.Network != "global/networks/custom-net" {
					t.Errorf("expected Network to be %q, got %q", "global/networks/custom-net", nic.Network)
				}
				if nic.Subnetwork != "regions/us-central1/subnetworks/custom-subnet" {
					t.Errorf("expected Subnetwork to be %q, got %q", "regions/us-central1/subnetworks/custom-subnet", nic.Subnetwork)
				}
			},
		},
		{
			name:    "custom_network_beta",
			network: "global/networks/custom-net",
			isBeta:  true,
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.InstancesBeta[0]
				if len(inst.Instance.NetworkInterfaces) != 1 {
					t.Fatalf("expected 1 NetworkInterface, got %d", len(inst.Instance.NetworkInterfaces))
				}
				if inst.Instance.NetworkInterfaces[0].Network != "global/networks/custom-net" {
					t.Errorf("expected Network to be %q, got %q", "global/networks/custom-net", inst.Instance.NetworkInterfaces[0].Network)
				}
			},
		},
		{
			name:    "pre_configured_nic_v1",
			network: "global/networks/custom-net",
			existingNICs: []*compute.NetworkInterface{
				{Network: "global/networks/existing-net"},
			},
			validate: func(t *testing.T, step *daisy.Step) {
				inst := step.CreateInstances.Instances[0]
				if len(inst.Instance.NetworkInterfaces) != 1 {
					t.Fatalf("expected 1 NetworkInterface, got %d", len(inst.Instance.NetworkInterfaces))
				}
				// Should NOT be overwritten by opts.Network
				if inst.Instance.NetworkInterfaces[0].Network != "global/networks/existing-net" {
					t.Errorf("expected Network to be %q, got %q", "global/networks/existing-net", inst.Instance.NetworkInterfaces[0].Network)
				}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			twf := NewTestWorkflowForUnitTest(tc.name, "image", "30m")
			twf.opts = &TestWorkflowOpts{
				Network: tc.network,
				Subnet:  tc.subnetwork,
			}

			step := &daisy.Step{
				CreateInstances: &daisy.CreateInstances{},
			}

			if tc.isBeta {
				inst := &daisy.InstanceBeta{
					Instance: computeBeta.Instance{Name: "vm1"},
				}
				if tc.existingNICsBeta != nil {
					inst.Instance.NetworkInterfaces = tc.existingNICsBeta
				}
				step.CreateInstances.InstancesBeta = []*daisy.InstanceBeta{inst}
			} else {
				inst := &daisy.Instance{
					Instance: compute.Instance{Name: "vm1"},
				}
				if tc.existingNICs != nil {
					inst.Instance.NetworkInterfaces = tc.existingNICs
				}
				step.CreateInstances.Instances = []*daisy.Instance{inst}
			}

			twf.wf.Steps = map[string]*daisy.Step{"create-vms": step}

			err := finalizeWorkflows(context.Background(), []*TestWorkflow{twf}, "gs://bucket", "/tmp")
			if err != nil {
				t.Fatalf("finalizeWorkflows failed: %v", err)
			}

			tc.validate(t, step)
		})
	}
}

func TestAppendCreateVMStep_SpecificReservationAndMachineType(t *testing.T) {
	specificAffV1 := &compute.ReservationAffinity{
		ConsumeReservationType: "SPECIFIC_RESERVATION",
		Key:                    "compute.googleapis.com/reservation-name",
		Values:                 []string{"integration-test-c3-metal"},
	}
	specificAffBeta := &computeBeta.ReservationAffinity{
		ConsumeReservationType: "SPECIFIC_RESERVATION",
		Key:                    "compute.googleapis.com/reservation-name",
		Values:                 []string{"integration-test-c3-metal"},
	}

	t.Run("v1_specific_reservation_with_reservation_bound_false", func(t *testing.T) {
		twf := NewTestWorkflowForUnitTest("name", "image", "30m")
		twf.MachineType = &compute.MachineType{Name: "c3-standard-192-metal"}
		twf.ReservationAffinity = specificAffV1
		twf.ReservationBound = false

		_, inst, err := twf.appendCreateVMStep([]*compute.Disk{{Name: "vm1"}}, &daisy.Instance{})
		if err != nil {
			t.Fatalf("appendCreateVMStep failed: %v", err)
		}
		if diff := cmp.Diff(specificAffV1, inst.ReservationAffinity); diff != "" {
			t.Errorf("inst.ReservationAffinity diff (-want +got):\n%s", diff)
		}
		if inst.Scheduling != nil && inst.Scheduling.ProvisioningModel != "" {
			t.Errorf("inst.Scheduling.ProvisioningModel = %q, want empty string when ReservationBound is false", inst.Scheduling.ProvisioningModel)
		}
	})

	t.Run("v1_specific_reservation_with_reservation_bound_true", func(t *testing.T) {
		twf := NewTestWorkflowForUnitTest("name", "image", "30m")
		twf.MachineType = &compute.MachineType{Name: "c3-standard-192-metal"}
		twf.ReservationAffinity = specificAffV1
		twf.ReservationBound = true

		_, inst, err := twf.appendCreateVMStep([]*compute.Disk{{Name: "vm1"}}, &daisy.Instance{})
		if err != nil {
			t.Fatalf("appendCreateVMStep failed: %v", err)
		}
		if diff := cmp.Diff(specificAffV1, inst.ReservationAffinity); diff != "" {
			t.Errorf("inst.ReservationAffinity diff (-want +got):\n%s", diff)
		}
		if inst.Scheduling == nil || inst.Scheduling.ProvisioningModel != "RESERVATION_BOUND" {
			t.Errorf("inst.Scheduling.ProvisioningModel = %v, want RESERVATION_BOUND when ReservationBound is true", inst.Scheduling)
		}
	})

	t.Run("v1_overridden_machine_type_skips_specific_reservation", func(t *testing.T) {
		twf := NewTestWorkflowForUnitTest("name", "image", "30m")
		twf.MachineType = &compute.MachineType{Name: "c3-standard-192-metal"}
		twf.ReservationAffinity = specificAffV1
		twf.ReservationBound = true

		customInst := &daisy.Instance{}
		customInst.MachineType = "n1-standard-4"
		_, inst, err := twf.appendCreateVMStep([]*compute.Disk{{Name: "vmfallback"}}, customInst)
		if err != nil {
			t.Fatalf("appendCreateVMStep failed: %v", err)
		}
		if inst.ReservationAffinity != nil {
			t.Errorf("inst.ReservationAffinity = %+v, want nil when MachineType differs from workflow MachineType", inst.ReservationAffinity)
		}
		if inst.Scheduling != nil && inst.Scheduling.ProvisioningModel != "" {
			t.Errorf("inst.Scheduling.ProvisioningModel = %q, want empty string when MachineType differs", inst.Scheduling.ProvisioningModel)
		}
	})

	t.Run("beta_specific_reservation_with_reservation_bound_false", func(t *testing.T) {
		twf := NewTestWorkflowForUnitTest("name", "image", "30m")
		twf.MachineType = &compute.MachineType{Name: "c3-standard-192-metal"}
		twf.ReservationAffinityBeta = specificAffBeta
		twf.ReservationBound = false

		_, inst, err := twf.appendCreateVMStepBeta([]*compute.Disk{{Name: "vm1"}}, &daisy.InstanceBeta{})
		if err != nil {
			t.Fatalf("appendCreateVMStepBeta failed: %v", err)
		}
		if diff := cmp.Diff(specificAffBeta, inst.ReservationAffinity); diff != "" {
			t.Errorf("inst.ReservationAffinity diff (-want +got):\n%s", diff)
		}
		if inst.Scheduling != nil && inst.Scheduling.ProvisioningModel != "" {
			t.Errorf("inst.Scheduling.ProvisioningModel = %q, want empty string when ReservationBound is false", inst.Scheduling.ProvisioningModel)
		}
	})

	t.Run("beta_overridden_machine_type_skips_specific_reservation", func(t *testing.T) {
		twf := NewTestWorkflowForUnitTest("name", "image", "30m")
		twf.MachineType = &compute.MachineType{Name: "c3-standard-192-metal"}
		twf.ReservationAffinityBeta = specificAffBeta
		twf.ReservationBound = true

		customInst := &daisy.InstanceBeta{}
		customInst.MachineType = "n1-standard-4"
		_, inst, err := twf.appendCreateVMStepBeta([]*compute.Disk{{Name: "vmfallback"}}, customInst)
		if err != nil {
			t.Fatalf("appendCreateVMStepBeta failed: %v", err)
		}
		if inst.ReservationAffinity != nil {
			t.Errorf("inst.ReservationAffinity = %+v, want nil when MachineType differs from workflow MachineType", inst.ReservationAffinity)
		}
		if inst.Scheduling != nil && inst.Scheduling.ProvisioningModel != "" {
			t.Errorf("inst.Scheduling.ProvisioningModel = %q, want empty string when MachineType differs", inst.Scheduling.ProvisioningModel)
		}
	})

	t.Run("force_machine_type_after_create_test_vm_clears_specific_reservation_in_finalize", func(t *testing.T) {
		twf := NewTestWorkflowForUnitTest("name", "image", "30m")
		twf.Image = &compute.Image{Architecture: "X86_64"}
		twf.MachineType = &compute.MachineType{Name: "c3-standard-192-metal"}
		twf.ReservationAffinity = specificAffV1
		twf.ReservationAffinityBeta = specificAffBeta
		twf.ReservationBound = true

		vm, err := twf.CreateTestVM("vm1")
		if err != nil {
			t.Fatalf("CreateTestVM failed: %v", err)
		}
		vm.ForceMachineType("n1-standard-4")

		vmBeta, err := twf.CreateTestVMBeta("vm-beta")
		if err != nil {
			t.Fatalf("CreateTestVMBeta failed: %v", err)
		}
		vmBeta.ForceMachineType("n1-standard-4")

		if err := finalizeWorkflows(t.Context(), []*TestWorkflow{twf}, "", ""); err != nil {
			t.Fatalf("finalizeWorkflows failed: %v", err)
		}

		createVMsStep := twf.wf.Steps[createVMsStepName]
		inst := createVMsStep.CreateInstances.Instances[0]
		if inst.ReservationAffinity != nil {
			t.Errorf("inst.ReservationAffinity = %+v, want nil after ForceMachineType and finalizeWorkflows", inst.ReservationAffinity)
		}
		if inst.Scheduling != nil && inst.Scheduling.ProvisioningModel != "" {
			t.Errorf("inst.Scheduling.ProvisioningModel = %q, want empty string after ForceMachineType and finalizeWorkflows", inst.Scheduling.ProvisioningModel)
		}

		instBeta := createVMsStep.CreateInstances.InstancesBeta[0]
		if instBeta.ReservationAffinity != nil {
			t.Errorf("instBeta.ReservationAffinity = %+v, want nil after ForceMachineType and finalizeWorkflows", instBeta.ReservationAffinity)
		}
		if instBeta.Scheduling != nil && instBeta.Scheduling.ProvisioningModel != "" {
			t.Errorf("instBeta.Scheduling.ProvisioningModel = %q, want empty string after ForceMachineType and finalizeWorkflows", instBeta.Scheduling.ProvisioningModel)
		}
	})
}

func TestNewTestWorkflowSkipsZonesWithoutMachineType(t *testing.T) {
	// us-central1-f does not offer c4a-standard-4 and us-west1-b does not exist.
	srv, client, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects/fake-project":
			fmt.Fprint(w, `{"Name":"fake-project"}`)
		case "/projects/fake-cloud/global/images/fakeos-arm":
			fmt.Fprint(w, `{"Name":"fakeos-arm", "Architecture":"ARM64"}`)
		case "/projects/fake-project/zones/us-central1-f", "/projects/fake-project/zones/us-east4-a":
			fmt.Fprintf(w, `{"Name":%q}`, path.Base(r.URL.Path))
		case "/projects/fake-project/zones/us-east4-a/machineTypes/c4a-standard-4":
			fmt.Fprint(w, `{"Name":"c4a-standard-4"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	if err != nil {
		t.Fatalf("daisycompute.NewTestClient() failed: %v", err)
	}
	defer srv.Close()

	tests := []struct {
		name      string
		zones     []string
		wantZones []string // opts.Zones after the call; the workflow uses the first one
		wantErr   bool
	}{
		{
			name:      "uses_next_zone_with_machine_type",
			zones:     []string{"us-central1-f", "us-east4-a", "us-west1-b"},
			wantZones: []string{"us-east4-a", "us-west1-b"},
		},
		{
			name:    "fails_when_no_zone_has_machine_type",
			zones:   []string{"us-central1-f", "us-west1-b"},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := &TestWorkflowOpts{
				Client:     client,
				Name:       "ssh",
				Image:      "projects/fake-cloud/global/images/fakeos-arm",
				Timeout:    "20m",
				Project:    "fake-project",
				Zone:       tc.zones[0],
				Zones:      tc.zones,
				ARM64Shape: "c4a-standard-4",
			}
			twf, err := NewTestWorkflow(opts, nil)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("NewTestWorkflow(zones: %v) succeeded, want error", tc.zones)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewTestWorkflow(zones: %v) failed: %v", tc.zones, err)
			}
			if diff := cmp.Diff(tc.wantZones, opts.Zones); diff != "" {
				t.Errorf("NewTestWorkflow(zones: %v) opts.Zones diff (-want +got):\n%s", tc.zones, diff)
			}
			if want := tc.wantZones[0]; twf.wf.Zone != want || twf.Zone.Name != want {
				t.Errorf("NewTestWorkflow(zones: %v) workflow zone = %q, compute zone = %q, want %q", tc.zones, twf.wf.Zone, twf.Zone.Name, want)
			}
		})
	}
}

func TestRunTestWorkflowWithRetries(t *testing.T) {
	// us-central1-f does not offer e2-standard-4.
	srv, client, err := daisycompute.NewTestClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/projects/fake-project":
			fmt.Fprint(w, `{"Name":"fake-project"}`)
		case "/projects/fake-cloud/global/images/fakeos":
			fmt.Fprint(w, `{"Name":"fakeos", "Architecture":"X86_64"}`)
		case "/projects/fake-project/zones/us-central1-b", "/projects/fake-project/zones/us-central1-f", "/projects/fake-project/zones/us-east4-a":
			fmt.Fprintf(w, `{"Name":%q}`, path.Base(r.URL.Path))
		case "/projects/fake-project/zones/us-central1-b/machineTypes/e2-standard-4", "/projects/fake-project/zones/us-east4-a/machineTypes/e2-standard-4":
			fmt.Fprint(w, `{"Name":"e2-standard-4"}`)
		case "/projects/fake-project/aggregated/instances", "/projects/fake-project/aggregated/disks", "/projects/fake-project/aggregated/subnetworks":
			// Lists made by cleanTestWorkflow between runs.
			fmt.Fprint(w, `{"items":{}}`)
		case "/projects/fake-project/global/networks", "/projects/fake-project/global/firewalls", "/projects/fake-project/global/routes":
			fmt.Fprint(w, `{"items":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	if err != nil {
		t.Fatalf("daisycompute.NewTestClient() failed: %v", err)
	}
	defer srv.Close()

	// The workflows below run one after another and share stockouts, the same
	// way workflows running in parallel in RunTests do.
	stockouts := newZoneStockouts()
	metrics := newTestMetrics(3)
	steps := []struct {
		name  string
		zones []string
		full  []string // zones that report a stockout
		want  []string // zones the workflow ran in, in order
	}{
		{
			// Runs out in us-central1-b, skips us-central1-f because it lacks
			// e2-standard-4, and passes in us-east4-a.
			name:  "ssh",
			zones: []string{"us-central1-b", "us-central1-f", "us-east4-a"},
			full:  []string{"us-central1-b"},
			want:  []string{"us-central1-b", "us-east4-a"},
		},
		{
			// Does not try us-central1-b, where ssh just ran out.
			name:  "metadata",
			zones: []string{"us-central1-b", "us-central1-f", "us-east4-a"},
			want:  []string{"us-east4-a"},
		},
		{
			// Runs out in us-east4-a. us-central1-b is the only zone left, so it
			// is tried even though ssh ran out there, and it passes.
			name:  "network",
			zones: []string{"us-east4-a", "us-central1-b"},
			full:  []string{"us-east4-a"},
			want:  []string{"us-east4-a", "us-central1-b"},
		},
	}
	for _, step := range steps {
		twf, err := NewTestWorkflow(&TestWorkflowOpts{
			Client:   client,
			Name:     step.name,
			Image:    "projects/fake-cloud/global/images/fakeos",
			Timeout:  "20m",
			Project:  "fake-project",
			Zone:     step.zones[0],
			Zones:    step.zones,
			X86Shape: "e2-standard-4",
		}, func(w *TestWorkflow) error {
			_, err := w.CreateTestVM("vm")
			return err
		})
		if err != nil {
			t.Fatalf("NewTestWorkflow(%s) failed: %v", step.name, err)
		}
		if err := twf.SetupFunc(twf); err != nil {
			t.Fatalf("SetupFunc(%s) failed: %v", step.name, err)
		}
		twf.wf.Project = "fake-project"
		if err := finalizeWorkflows(t.Context(), []*TestWorkflow{twf}, "gs://bucket", "/tmp"); err != nil {
			t.Fatalf("finalizeWorkflows(%s) failed: %v", step.name, err)
		}

		var ran []string
		run := func(_ context.Context, wf *daisy.Workflow) error {
			ran = append(ran, wf.Zone)
			// Like daisy's wf.Run, rewrite the VM machine type into a full URL.
			vm := wf.Steps[createVMsStepName].CreateInstances.Instances[0]
			vm.MachineType = fmt.Sprintf("projects/%s/zones/%s/machineTypes/%s", wf.Project, wf.Zone, path.Base(vm.MachineType))
			if slices.Contains(step.full, wf.Zone) {
				return fmt.Errorf("ZONE_RESOURCE_POOL_EXHAUSTED in %s", wf.Zone)
			}
			return nil
		}
		if _, _, err := runTestWorkflowWithRetries(t.Context(), twf, metrics, stockouts, "gs://bucket", "/tmp", run); err != nil {
			t.Fatalf("runTestWorkflowWithRetries(%s) failed: %v", step.name, err)
		}
		if diff := cmp.Diff(step.want, ran); diff != "" {
			t.Errorf("runTestWorkflowWithRetries(%s) zones run (-want +got):\n%s", step.name, diff)
		}
	}

	// network passed in us-central1-b after the ssh stockout there, so that
	// stockout is cleared. The network stockout in us-east4-a is kept.
	if got := stockouts.nextZone("fake-project", "e2-standard-4", []string{"us-east4-a", "us-central1-b"}, nil); got != "us-central1-b" {
		t.Errorf("stockouts.nextZone() after all steps = %q, want us-central1-b", got)
	}

	errCases := []struct {
		name           string
		zones          []string
		runErrs        map[string]error
		wantSubstr     string
		wantSetupError bool
	}{
		{
			name:           "stockout_with_retry_setup_error",
			zones:          []string{"us-central1-b", "us-central1-f"},
			runErrs:        map[string]error{"us-central1-b": fmt.Errorf("ZONE_RESOURCE_POOL_EXHAUSTED")},
			wantSubstr:     "ZONE_RESOURCE_POOL_EXHAUSTED",
			wantSetupError: true,
		},
		{
			name:  "stockout_without_setup_error",
			zones: []string{"us-central1-b", "us-east4-a"},
			runErrs: map[string]error{
				"us-central1-b": fmt.Errorf("ZONE_RESOURCE_POOL_EXHAUSTED"),
				"us-east4-a":    fmt.Errorf("ZONE_RESOURCE_POOL_EXHAUSTED"),
			},
			wantSubstr:     "ZONE_RESOURCE_POOL_EXHAUSTED",
			wantSetupError: false,
		},
		{
			name:  "non_stockout_after_setup_skip",
			zones: []string{"us-central1-b", "us-central1-f", "us-east4-a"},
			runErrs: map[string]error{
				"us-central1-b": fmt.Errorf("ZONE_RESOURCE_POOL_EXHAUSTED"),
				"us-east4-a":    fmt.Errorf("test failed"),
			},
			wantSubstr:     "test failed",
			wantSetupError: false,
		},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			twf, err := NewTestWorkflow(&TestWorkflowOpts{
				Client:   client,
				Name:     tc.name,
				Image:    "projects/fake-cloud/global/images/fakeos",
				Timeout:  "20m",
				Project:  "fake-project",
				Zone:     tc.zones[0],
				Zones:    tc.zones,
				X86Shape: "e2-standard-4",
			}, func(w *TestWorkflow) error {
				_, err := w.CreateTestVM("vm")
				return err
			})
			if err != nil {
				t.Fatalf("NewTestWorkflow() failed: %v", err)
			}
			if err := twf.SetupFunc(twf); err != nil {
				t.Fatalf("SetupFunc() failed: %v", err)
			}
			twf.wf.Project = "fake-project"
			if err := finalizeWorkflows(t.Context(), []*TestWorkflow{twf}, "gs://bucket", "/tmp"); err != nil {
				t.Fatalf("finalizeWorkflows() failed: %v", err)
			}
			_, _, err = runTestWorkflowWithRetries(t.Context(), twf, newTestMetrics(1), newZoneStockouts(), "gs://bucket", "/tmp", func(_ context.Context, wf *daisy.Workflow) error {
				return tc.runErrs[wf.Zone]
			})
			if err == nil {
				t.Fatalf("runTestWorkflowWithRetries(zones: %v) = nil, want error containing %q", tc.zones, tc.wantSubstr)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Errorf("runTestWorkflowWithRetries(zones: %v) err = %q, want substring %q", tc.zones, err, tc.wantSubstr)
			}
			hasSetupErr := strings.Contains(err.Error(), "retry setup also failed")
			if hasSetupErr != tc.wantSetupError {
				t.Errorf("runTestWorkflowWithRetries(zones: %v) err = %q, has retry setup error = %v, want %v", tc.zones, err, hasSetupErr, tc.wantSetupError)
			}
		})
	}
}

func TestZoneStockoutsClear(t *testing.T) {
	k := stockoutKey{project: "fake-project", zone: "us-central1-b", machineType: "e2-standard-4"}
	zones := []string{"us-central1-b", "us-east4-a"}

	tests := []struct {
		name   string
		add    bool
		offset time.Duration
		want   string
	}{
		{
			name:   "keeps_stockout_recorded_after_start",
			add:    true,
			offset: -time.Second,
			want:   "us-east4-a",
		},
		{
			name:   "clears_stockout_recorded_before_start",
			add:    true,
			offset: time.Second,
			want:   "us-central1-b",
		},
		{
			name: "ignores_missing_key",
			want: "us-central1-b",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newZoneStockouts()
			if tc.add {
				s.add(k)
			}
			s.clear(k, time.Now().Add(tc.offset))
			if got := s.nextZone(k.project, k.machineType, zones, nil); got != tc.want {
				t.Errorf("nextZone() after clear(offset=%v) = %q, want %q", tc.offset, got, tc.want)
			}
		})
	}
}

func TestStockoutMachineType(t *testing.T) {
	tests := []struct {
		name string
		step *daisy.Step
		want string
	}{
		{
			name: "v1_instance_url",
			step: &daisy.Step{
				CreateInstances: &daisy.CreateInstances{
					Instances: []*daisy.Instance{
						{Instance: compute.Instance{MachineType: "projects/p/zones/z/machineTypes/c3-standard-4"}},
					},
				},
			},
			want: "c3-standard-4",
		},
		{
			name: "v1_instance_empty_machine_type_falls_back",
			step: &daisy.Step{
				CreateInstances: &daisy.CreateInstances{
					Instances: []*daisy.Instance{
						{Instance: compute.Instance{Name: "vm1"}},
					},
				},
			},
			want: "n1-standard-1",
		},
		{
			name: "beta_instance_url",
			step: &daisy.Step{
				CreateInstances: &daisy.CreateInstances{
					InstancesBeta: []*daisy.InstanceBeta{
						{Instance: computeBeta.Instance{MachineType: "projects/p/zones/z/machineTypes/c3d-standard-4"}},
					},
				},
			},
			want: "c3d-standard-4",
		},
		{
			name: "beta_instance_empty_machine_type_falls_back",
			step: &daisy.Step{
				CreateInstances: &daisy.CreateInstances{
					InstancesBeta: []*daisy.InstanceBeta{
						{Instance: computeBeta.Instance{Name: "vm1"}},
					},
				},
			},
			want: "n1-standard-1",
		},
		{
			name: "no_create_vms_step_falls_back",
			want: "n1-standard-1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			twf := NewTestWorkflowForUnitTest("test", "image", "30m")
			twf.MachineType = &compute.MachineType{Name: "n1-standard-1"}
			if tc.step != nil {
				twf.wf.Steps[createVMsStepName] = tc.step
			}
			if got := stockoutMachineType(twf); got != tc.want {
				t.Errorf("stockoutMachineType(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}
