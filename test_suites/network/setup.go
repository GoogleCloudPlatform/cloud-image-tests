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

// Package network is a CIT suite for testing network configuration functionality.
package network

import (
	"regexp"
	"strings"

	"github.com/GoogleCloudPlatform/cloud-image-tests"
	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
	daisy "github.com/GoogleCloudPlatform/compute-daisy"
	"google.golang.org/api/compute/v1"
)

// Name is the name of the test package. It must match the directory name.
var Name = "network"

// InstanceConfig for setting up test VMs.
type InstanceConfig struct {
	name string
	ip   string
}

var vm1Config = InstanceConfig{name: "ping1", ip: "192.168.0.2"}
var vm2Config = InstanceConfig{name: "ping2", ip: "192.168.0.3"}

// TestSetup sets up the test workflow.
func TestSetup(t *imagetest.TestWorkflow) error {
	network1, err := t.CreateNetwork("network-1", false)
	if err != nil {
		return err
	}
	subnetwork1, err := network1.CreateSubnetwork("subnetwork-1", "10.128.0.0/20")
	if err != nil {
		return err
	}
	subnetwork1.AddSecondaryRange("secondary-range", "10.14.0.0/16")
	if err := network1.CreateFirewallRule("allow-tcp-net1", "tcp", nil, []string{"10.128.0.0/20"}); err != nil {
		return err
	}

	network2, err := t.CreateNetwork("network-2", false)
	if err != nil {
		return err
	}
	subnetwork2, err := network2.CreateSubnetwork("subnetwork-2", "192.168.0.0/16")
	if err != nil {
		return err
	}
	if err := network2.CreateFirewallRule("allow-tcp-net2", "tcp", nil, []string{"192.168.0.0/16"}); err != nil {
		return err
	}

	vm1, err := t.CreateTestVM(vm1Config.name)
	if err != nil {
		return err
	}
	if err := vm1.AddCustomNetwork(network1, subnetwork1); err != nil {
		return err
	}
	if err := vm1.AddCustomNetwork(network2, subnetwork2); err != nil {
		return err
	}
	if err := vm1.SetPrivateIP(network2, vm1Config.ip); err != nil {
		return err
	}
	vm1.RunTests("TestStaticIP|TestSendPing|TestDHCP|TestDefaultMTU|TestNTP|TestMlx5UnmanagedConfig")

	multinictests := "TestWaitForPing"
	// TODO(b/485679396): Remove this skip once the bug is fixed.
	// We are skipping on SLES 15 and 16 because network route is added via cloud-netconfig.service instead of guest-agent.
	// The alias IP test currently only checks whether the alias IP route is added by the guest agent,
	// rather than just checking for whether the route exists
	if !utils.HasFeature(t.Image, "WINDOWS") && !strings.Contains(t.Image.Name, "sles-15") && !strings.Contains(t.Image.Name, "sles-16") && !strings.Contains(t.Image.Name, "opensuse-leap") && !strings.Contains(t.Image.Name, "ubuntu-1604") && !strings.Contains(t.Image.Name, "ubuntu-pro-1604") && !utils.IsCOS(t.Image.Name) {
		multinictests += "|TestAlias|TestIPv6Alias|TestGgactlCommand|TestNetworkManagerRestart"
	}

	// VM2 for multiNIC
	networkRebootInst := &daisy.Instance{}
	networkRebootInst.Metadata = map[string]string{imagetest.ShouldRebootDuringTest: "true"}
	networkRebootInst.Tags = &compute.Tags{
		Items: []string{
			"vmexp-select-all-active-experiments",
			"vmexp-enable-metadata-server-include-ipv6-alias",
		},
	}
	vm2, err := t.CreateTestVMFromInstance(networkRebootInst, []*compute.Disk{{Name: vm2Config.name}})
	if err != nil {
		return err
	}
	vm2.AddMetadata("enable-guest-attributes", "TRUE")
	if err := vm2.AddCustomNetwork(network1, subnetwork1); err != nil {
		return err
	}
	if err := vm2.AddCustomNetwork(network2, subnetwork2); err != nil {
		return err
	}
	if err := vm2.SetPrivateIP(network2, vm2Config.ip); err != nil {
		return err
	}
	if err := vm2.AddAliasIPRanges("10.14.8.0/24", "secondary-range"); err != nil {
		return err
	}
	// TODO: Configure subnetwork1 with StackType: "IPV4_IPV6" and attach IPv6
	// alias ranges on vm2 once google_api/compute exposes NetworkInterface.AliasIpv6Ranges.
	// Until then, TestIPv6Alias* skips cleanly when ipv6-aliases is absent from MDS.
	if err := vm2.Reboot(); err != nil {
		return err
	}
	el7Re := regexp.MustCompile(`(centos|rhel)-7`)
	if utils.HasFeature(t.Image, "GVNIC") && !el7Re.MatchString(t.Image.Family) {
		multinictests += "|TestGVNIC"
		vm2.UseGVNIC()
	}
	vm2.RunTests(multinictests)

	if el7Re.MatchString(t.Image.Family) {
		vm3, err := t.CreateTestVM("testGVNICEl7")
		if err != nil {
			return err
		}
		vm3.RunTests("TestGVNIC")
		vm3.UseGVNIC()
	}

	return nil
}
