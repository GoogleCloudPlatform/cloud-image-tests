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
	"context"
	"fmt"
	fs "io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
	"github.com/GoogleCloudPlatform/cloud-image-tests/utils/networkutils"
	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"

	pb "github.com/GoogleCloudPlatform/cloud-image-tests/test_suites/networkconfig/config_expectations_proto"
)

var (
	virtioRXIRQRe = regexp.MustCompile(`virtio\d+-input\.(\d+)`)
	virtioTXIRQRe = regexp.MustCompile(`virtio\d+-output\.(\d+)`)

	// GVE IRQ names are different across different kernel versions, so check for both.
	//
	// Additionally, note that the decimal value doesn't directly map to the queue index generally.
	// The TX queues are directly mapped, but the RX queues are mapped after the last TX queue as
	// a function of total notify blocks.
	gveNotifyIRQRe      = regexp.MustCompile(`gve-ntfy-blk(\d+)@.*`)
	gveOlderNotifyIRQRe = regexp.MustCompile(`.*-ntfy-block\.(\d+)`)

	txQueueRe     = regexp.MustCompile(`tx-(\d+)`)
	idpfTxRxIRQRe = regexp.MustCompile(`.*TxRx-(\d+)`)
)

type systemKey struct {
	machineType string
	nicTypes    []string
}

func matchKey(a, b *systemKey) bool {
	if a == nil || b == nil {
		return false
	}
	if a.machineType != b.machineType {
		return false
	}
	return slices.Equal(a.nicTypes, b.nicTypes)
}

func expectedConfigForMachine(configExpectations *pb.ConfigExpectations, machineType string, nicTypes []string, kernelVersion string) (*pb.SystemConfig, error) {
	thisSystemKey := &systemKey{machineType: machineType, nicTypes: nicTypes}
	for _, config := range configExpectations.GetConfigExpectations() {
		var configNicTypes []string
		for _, nic := range config.GetNics() {
			configNicTypes = append(configNicTypes, nic.GetType())
		}
		configSystemKey := &systemKey{
			machineType: config.GetMachineType(),
			nicTypes:    configNicTypes,
		}
		if matchKey(configSystemKey, thisSystemKey) {
			if minVer := config.GetGuestOsSelector().GetMinKernelVersion(); minVer != "" && networkutils.CompareKernelVersion(kernelVersion, minVer) < 0 {
				continue
			}
			if maxVer := config.GetGuestOsSelector().GetMaxKernelVersion(); maxVer != "" && networkutils.CompareKernelVersion(kernelVersion, maxVer) > 0 {
				continue
			}
			return config, nil
		}
	}
	return nil, fmt.Errorf("no config expectation found for machine type %q, nic types %v, and kernel version %q", machineType, nicTypes, kernelVersion)
}

func deviceIRQs(ifaceName string) ([]int, error) {
	deviceRealPath, err := filepath.EvalSymlinks(fmt.Sprintf("/sys/class/net/%s/device", ifaceName))
	if err != nil {
		return nil, fmt.Errorf("failed to resolve device path for %q: %v", ifaceName, err)
	}

	// virtio devices have the MSI interrupts in a subdirectory of the parent directory,
	// while most other devices have them in a subdirectory of the device itself.
	var deviceIRQsPath string
	candidatePaths := []string{
		filepath.Join(deviceRealPath, "msi_irqs"),
		filepath.Join(deviceRealPath, "..", "msi_irqs"),
	}
	for _, path := range candidatePaths {
		if utils.Exists(path, utils.TypeDir) {
			deviceIRQsPath = path
			break
		}
	}
	if deviceIRQsPath == "" {
		return nil, fmt.Errorf("device IRQs file does not exist for %q", ifaceName)
	}

	var irqs []int
	err = filepath.WalkDir(deviceIRQsPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == deviceIRQsPath {
			return nil
		}

		baseAsInt, err := strconv.Atoi(d.Name())
		if err != nil {
			return fmt.Errorf("unexpected non-integer device IRQ name %q in %q: %w", d.Name(), deviceIRQsPath, err)
		}

		allegedProcPath := fmt.Sprintf("/proc/irq/%d", baseAsInt)
		if !utils.Exists(allegedProcPath, utils.TypeDir) {
			// This is a normal state in the kernel. It just indicates that we overallocated MSI
			// interrupts, and are only using a subset of them.
			return nil
		}
		irqs = append(irqs, baseAsInt)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking device IRQs path %q: %w", deviceIRQsPath, err)
	}
	if len(irqs) == 0 {
		return nil, fmt.Errorf("deviceIRQs found no active proc IRQs in %q", deviceIRQsPath)
	}

	return irqs, nil
}

// findFileWithRegex walks the given directory, returning the first match group for an arbitrary
// matching file name in dirPath. Returns an empty string if no match is found, or an error if
// the walk fails.
func findFileWithRegex(dirPath string, r *regexp.Regexp) (string, error) {
	ret := ""
	err := filepath.WalkDir(dirPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		matches := r.FindStringSubmatch(d.Name())
		if len(matches) < 2 {
			return nil
		}
		ret = matches[1]
		return filepath.SkipAll
	})
	if err != nil {
		return "", err
	}
	return ret, nil
}

func virtioRXQueueIndex(irqPath string) (found bool, index int, err error) {
	fileName, err := findFileWithRegex(irqPath, virtioRXIRQRe)
	if err != nil {
		return
	}
	if fileName == "" {
		return
	}
	index, err = strconv.Atoi(fileName)
	if err != nil {
		return
	}

	found = true
	return
}

func virtioTXQueueIndex(irqPath string) (bool, int, error) {
	fileName, err := findFileWithRegex(irqPath, virtioTXIRQRe)
	if err != nil {
		return false, 0, err
	}
	if fileName == "" {
		return false, 0, nil
	}
	index, err := strconv.Atoi(fileName)
	if err != nil {
		return false, 0, err
	}
	return true, index, nil
}

func gveQueueIndex(irqPath string, isRX bool, queueCounts *networkutils.EthtoolQueueCounts) (bool, int, error) {
	candidateRegexes := []*regexp.Regexp{gveNotifyIRQRe, gveOlderNotifyIRQRe}
	var fileName string
	for _, re := range candidateRegexes {
		if f, err := findFileWithRegex(irqPath, re); err != nil {
			return false, 0, err
		} else if f != "" {
			fileName = f
			break
		}
	}
	if fileName == "" {
		return false, 0, nil
	}
	index, err := strconv.Atoi(fileName)
	if err != nil {
		return false, 0, err
	}

	// Mathematically inverse the GVE driver's logic, which is roughly:
	//   gve_tx_idx_to_ntfy(queue_index) = queue_index
	//   gve_rx_idx_to_ntfy(queue_index) = (num_ntfy_blks / 2) + queue_index
	//
	// Note that the number of notify blocks is based on the maximum number of queues, not
	// the currently configured number.
	maxTX := queueCounts.EffectiveMaxTXQueues()
	if isRX && index >= maxTX {
		index -= maxTX
		return true, index, nil
	}
	if !isRX && index < maxTX {
		return true, index, nil
	}

	return false, 0, nil
}

func hasIDPFZeroBasedIRQs(irqs []int) bool {
	for _, irqNumber := range irqs {
		path := fmt.Sprintf("/proc/irq/%d", irqNumber)
		if fileName, err := findFileWithRegex(path, idpfTxRxIRQRe); err == nil && fileName == "0" {
			return true
		}
	}
	return false
}

func idpfQueueIndex(irqPath string, isZeroBased bool) (bool, int, error) {
	fileName, err := findFileWithRegex(irqPath, idpfTxRxIRQRe)
	if err != nil {
		return false, 0, err
	}
	if fileName == "" {
		return false, 0, nil
	}
	index, err := strconv.Atoi(fileName)
	if err != nil {
		return false, 0, err
	}
	// Older/downstream Linux idpf drivers use 1-based vector indices (e.g. TxRx-1 .. TxRx-16).
	// Upstream Linux kernel idpf drivers (e.g. kernel 6.11+) use 0-based vector indices (e.g. TxRx-0 .. TxRx-15).
	if !isZeroBased && index >= 1 {
		index--
	}
	return true, index, nil
}

// rxQueueIndex returns the index of the RX queue for the given IRQ path.
// Returns -1 if no RX queue is found, or an error if the calculation fails unexpectedly.
func rxQueueIndex(irqPath string, queueCounts *networkutils.EthtoolQueueCounts, isIDPFZeroBased bool) (int, error) {
	if found, index, err := virtioRXQueueIndex(irqPath); err != nil {
		return -1, err
	} else if found {
		return index, nil
	}

	if found, index, err := gveQueueIndex(irqPath, true /*isRX*/, queueCounts); err != nil {
		return -1, err
	} else if found {
		return index, nil
	}

	if found, index, err := idpfQueueIndex(irqPath, isIDPFZeroBased); err != nil {
		return -1, err
	} else if found {
		return index, nil
	}

	return -1, nil
}

// txQueueIndex returns the index of the TX queue for the given IRQ path.
// Returns -1 if no TX queue is found, or an error if the calculation fails unexpectedly.
func txQueueIndex(irqPath string, queueCounts *networkutils.EthtoolQueueCounts, isIDPFZeroBased bool) (int, error) {
	if found, index, err := virtioTXQueueIndex(irqPath); err != nil {
		return -1, err
	} else if found {
		return index, nil
	}

	if found, index, err := gveQueueIndex(irqPath, false /*isRX*/, queueCounts); err != nil {
		return -1, err
	} else if found {
		return index, nil
	}

	if found, index, err := idpfQueueIndex(irqPath, isIDPFZeroBased); err != nil {
		return -1, err
	} else if found {
		return index, nil
	}

	return -1, nil
}

type irqCPULists struct {
	rxIRQAffinity map[int]string
	txIRQAffinity map[int]string
}

func queueIndexToIRQs(irqs []int, queueCounts *networkutils.EthtoolQueueCounts) (*irqCPULists, error) {
	irqCPUListsMap := &irqCPULists{
		rxIRQAffinity: make(map[int]string),
		txIRQAffinity: make(map[int]string),
	}
	isIDPFZeroBased := hasIDPFZeroBasedIRQs(irqs)
	for _, irqNumber := range irqs {
		path := fmt.Sprintf("/proc/irq/%d", irqNumber)
		if !utils.Exists(path, utils.TypeDir) {
			return nil, fmt.Errorf("IRQ %d does not have a corresponding directory %q", irqNumber, path)
		}

		cpusetFile := filepath.Join(path, "smp_affinity")
		if !utils.Exists(cpusetFile, utils.TypeFile) {
			return nil, fmt.Errorf("IRQ %d does not have a corresponding file %q", irqNumber, cpusetFile)
		}
		cpusetBytes, err := os.ReadFile(cpusetFile)
		if err != nil {
			return nil, fmt.Errorf("failed to read %q: %w", cpusetFile, err)
		}
		cpuset, err := networkutils.ParseCpusetMask(string(cpusetBytes))
		if err != nil {
			return nil, fmt.Errorf("failed to parse smp_affinity for IRQ %d: %w", irqNumber, err)
		}
		cpuListStr := cpuset.ListString()

		rxQueueIndex, err := rxQueueIndex(path, queueCounts, isIDPFZeroBased)
		if err != nil {
			return nil, err
		}
		txQueueIndex, err := txQueueIndex(path, queueCounts, isIDPFZeroBased)
		if err != nil {
			return nil, err
		}

		if rxQueueIndex >= 0 && rxQueueIndex < queueCounts.EffectiveCurrentRXQueues() {
			irqCPUListsMap.rxIRQAffinity[rxQueueIndex] = cpuListStr
		}
		if txQueueIndex >= 0 && txQueueIndex < queueCounts.EffectiveCurrentTXQueues() {
			irqCPUListsMap.txIRQAffinity[txQueueIndex] = cpuListStr
		}
	}
	return irqCPUListsMap, nil
}

func deviceNICType(ifaceName string) (string, error) {
	cmd := exec.Command("ethtool", "-i", ifaceName)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to run `ethtool -i %q`: %w", ifaceName, err)
	}
	outStr := string(out)
	matches := networkutils.EthtoolDriverRe.FindStringSubmatch(outStr)
	if len(matches) < 2 {
		return "", fmt.Errorf("failed to find driver in `ethtool -i %q` output: %q", ifaceName, outStr)
	}
	driver := matches[1]

	switch driver {
	case "virtio_net":
		return networkutils.NICTypeVIRTIONET, nil
	case "gve":
		return networkutils.NICTypeGVNIC, nil
	case "gvnic":
		return networkutils.NICTypeGVNIC, nil
	case "idpf":
		{
			// This driver is used for both IDPF and IRDMA, but only IRDMA has the
			// infiniband subdirectory. This is the same mechanism used by set_multiqueue.
			hasInfiniband := utils.Exists(fmt.Sprintf("/sys/class/net/%s/device/infiniband", ifaceName), utils.TypeDir)
			if hasInfiniband {
				return networkutils.NICTypeIRDMA, nil
			}
			return networkutils.NICTypeIDPF, nil
		}
	case "mlx5_core":
		return networkutils.NICTypeMRDMA, nil
	default:
		return "", fmt.Errorf("unknown driver type %q", driver)
	}
}

func queueIndexToXPS(nicName string) (map[int]string, error) {
	txQueueToXPS := make(map[int]string)
	queuesPath := fmt.Sprintf("/sys/class/net/%s/queues", nicName)
	err := filepath.WalkDir(queuesPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		match := txQueueRe.FindStringSubmatch(d.Name())
		if len(match) != 2 {
			return nil
		}
		queueIndex, err := strconv.Atoi(match[1])
		if err != nil {
			return fmt.Errorf("unexpected non-integer tx queue name %q: %w", d.Name(), err)
		}

		xpsCpusFile := filepath.Join(path, "xps_cpus")
		xpsCPUSetBytes, err := os.ReadFile(xpsCpusFile)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to read xps_cpus for %q: %w", d.Name(), err)
		}

		xpsCPUSet, err := networkutils.ParseCpusetMask(string(xpsCPUSetBytes))
		if err != nil {
			return fmt.Errorf("failed to parse xps_cpus for %q: %w", d.Name(), err)
		}
		xpsCPUListStr := xpsCPUSet.ListString()

		txQueueToXPS[queueIndex] = xpsCPUListStr
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking queues path %q: %w", queuesPath, err)
	}
	return txQueueToXPS, nil
}

func queueCountsForInterface(ifaceName string) (*networkutils.EthtoolQueueCounts, error) {
	cmd := exec.Command("ethtool", "-l", ifaceName)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to run `ethtool -l %q`: %w", ifaceName, err)
	}
	return networkutils.ParseEthtoolLOutput(string(out))
}

func ringSizesForInterface(ifaceName string) (*networkutils.EthtoolRingSizes, error) {
	cmd := exec.Command("ethtool", "-g", ifaceName)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to run `ethtool -g %q`: %w", ifaceName, err)
	}
	return networkutils.ParseEthtoolGOutput(string(out))
}

func numaNodeForInterface(ifaceName string) (*int32, error) {
	numaNodeFile := filepath.Join("/sys/class/net", ifaceName, "device/numa_node")
	numaNodeBytes, err := os.ReadFile(numaNodeFile)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read %q: %w", numaNodeFile, err)
	}
	numaNode, err := strconv.Atoi(strings.TrimSpace(string(numaNodeBytes)))
	if err != nil {
		return nil, fmt.Errorf("failed to parse numa_node %q: %w", numaNodeFile, err)
	}
	return proto.Int32(int32(numaNode)), nil
}

func buildQueuesXPSOnly(txQueueToXPS map[int]string) ([]*pb.TxQueue, error) {
	var txQueues []*pb.TxQueue
	for txQueueIndex, xpsCPUListStr := range txQueueToXPS {
		txQueues = append(txQueues, pb.TxQueue_builder{
			Index:      proto.Int32(int32(txQueueIndex)),
			XpsCpulist: proto.String(xpsCPUListStr),
		}.Build())
	}
	return txQueues, nil
}

func buildQueues(nicType string, irqCPULists *irqCPULists, txQueueToXPS map[int]string) ([]*pb.TxQueue, []*pb.RxQueue, error) {
	// The guest environment don't configure IRQs for IRDMA and MRDMA.
	// We may wish to assert on this in the future (i.e. values from the driver), but for now we
	// ignore it.
	switch nicType {
	case networkutils.NICTypeIRDMA, networkutils.NICTypeMRDMA:
		txQueues, err := buildQueuesXPSOnly(txQueueToXPS)
		if err != nil {
			return nil, nil, err
		}
		return txQueues, nil, nil
	default:
		// continue
	}

	if len(irqCPULists.txIRQAffinity) != len(txQueueToXPS) {
		return nil, nil, fmt.Errorf("number of tx queues in IRQs (%d) does not match number of tx queues in XPS (%d)", len(irqCPULists.txIRQAffinity), len(txQueueToXPS))
	}

	var txQueues []*pb.TxQueue
	for txQueueIndex, irqList := range irqCPULists.txIRQAffinity {
		txQueues = append(txQueues, pb.TxQueue_builder{
			Index:      proto.Int32(int32(txQueueIndex)),
			IrqCpulist: proto.String(irqList),
			XpsCpulist: proto.String(txQueueToXPS[txQueueIndex]),
		}.Build())
	}

	var rxQueues []*pb.RxQueue
	for rxQueueIndex, irqList := range irqCPULists.rxIRQAffinity {
		rxQueues = append(rxQueues, pb.RxQueue_builder{
			Index:      proto.Int32(int32(rxQueueIndex)),
			IrqCpulist: proto.String(irqList),
		}.Build())
	}
	return txQueues, rxQueues, nil
}

func thisSystemConfig(mdsIfaces []networkutils.NetworkInterface) (*pb.SystemConfig, error) {
	var nics []*pb.NicExpectation
	for _, mdsIface := range mdsIfaces {
		systemIface, err := utils.GetInterfaceByMAC(mdsIface.MAC)
		if err != nil {
			return nil, fmt.Errorf("getting interface for MAC %q: %w", mdsIface.MAC, err)
		}
		nicName := systemIface.Name

		nicType, err := deviceNICType(nicName)
		if err != nil {
			return nil, fmt.Errorf("getting NIC type for %q: %w", nicName, err)
		}

		queueCounts, err := queueCountsForInterface(nicName)
		if err != nil {
			return nil, fmt.Errorf("parsing ethtool -l output for %q: %w", nicName, err)
		}

		var queueToIRQs *irqCPULists
		if nicType != networkutils.NICTypeIRDMA && nicType != networkutils.NICTypeMRDMA {
			irqs, err := deviceIRQs(nicName)
			if err != nil {
				return nil, fmt.Errorf("getting device IRQs for %q: %w", nicName, err)
			}
			queueToIRQs, err = queueIndexToIRQs(irqs, queueCounts)
			if err != nil {
				return nil, fmt.Errorf("converting IRQs to queue index to IRQs for %q: %w", nicName, err)
			}
		}

		txQueueToXPS, err := queueIndexToXPS(nicName)
		if err != nil {
			return nil, fmt.Errorf("getting XPS for %q: %w", nicName, err)
		}

		txQueues, rxQueues, err := buildQueues(nicType, queueToIRQs, txQueueToXPS)
		if err != nil {
			return nil, fmt.Errorf("building queues for %q: %w", nicName, err)
		}

		numaNode, err := numaNodeForInterface(nicName)
		if err != nil {
			return nil, fmt.Errorf("getting NUMA node for %q: %w", nicName, err)
		}

		nicBuilder := pb.NicExpectation_builder{
			Type:     proto.String(nicType),
			TxQueues: txQueues,
			RxQueues: rxQueues,
			NumaNode: numaNode,
		}

		if rings, err := ringSizesForInterface(nicName); err == nil {
			if rings.CurrentRX >= 0 {
				nicBuilder.RxRingSize = proto.Int32(int32(rings.CurrentRX))
			}
			if rings.CurrentTX >= 0 {
				nicBuilder.TxRingSize = proto.Int32(int32(rings.CurrentTX))
			}
		} else {
			return nil, fmt.Errorf("getting ring sizes for %q: %w", nicName, err)
		}

		nics = append(nics, nicBuilder.Build())
	}

	return pb.SystemConfig_builder{
		Nics: nics,
	}.Build(), nil
}

func expectedSystemConfig(ctx context.Context, configExpectations *pb.ConfigExpectations, mdsIfaces []networkutils.NetworkInterface) (*pb.SystemConfig, error) {
	machineTypePath, err := utils.GetMetadata(ctx, "instance", "machine-type")
	if err != nil {
		return nil, fmt.Errorf("getting machine type: %w", err)
	}
	machineType := filepath.Base(machineTypePath)

	var nicTypes []string
	for _, mdsIface := range mdsIfaces {
		nicTypes = append(nicTypes, mdsIface.NICType)
	}

	kernelVersionCmd := exec.CommandContext(ctx, "uname", "-r")
	kernelVersionOut, err := kernelVersionCmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("getting kernel version: %w", err)
	}
	kernelVersion := strings.TrimSpace(string(kernelVersionOut))

	wantSystemConfig, err := expectedConfigForMachine(configExpectations, machineType, nicTypes, kernelVersion)
	if err != nil {
		return nil, fmt.Errorf("expectedConfigForMachine(%q, %v, %q): %w", machineType, nicTypes, kernelVersion, err)
	}
	return wantSystemConfig, nil
}

func TestDeviceConfig(t *testing.T) {
	ctx := utils.Context(t)

	configExpectations, err := parseConfigExpectations()
	if err != nil {
		t.Fatalf("parseConfigExpectations() = err %v want nil", err)
	}

	mdsIfaces, err := networkutils.ListMDSIfaces(ctx)
	switch {
	case err != nil:
		t.Fatalf("ListMDSIfaces(ctx) = err %v want nil", err)
	case len(mdsIfaces) == 0:
		t.Fatalf("no network interfaces found in metadata")
	}

	// Look up the expected system config using the full metadata NIC list first,
	// since config_expectations keys machine entries by all attached NIC types
	// (including IRDMA).
	wantSystemConfig, err := expectedSystemConfig(ctx, configExpectations, mdsIfaces)
	if err != nil {
		t.Fatalf("expectedSystemConfig(ctx, configExpectations, mdsIfaces) = err: %v, want nil", err)
	}

	constraints, err := guestOSConstraints(ctx, configExpectations.GetGuestOsConstraints())
	if err != nil {
		t.Fatalf("guestOSConstraints(ctx, ...) = err: %v, want nil", err)
	}

	// IRDMA devices have undefined behavior on guest OSes without an IRDMA
	// driver (the guest binds them as generic IDPF without InfiniBand), so
	// remove them from both wantSystemConfig and gotSystemConfig before diffing.
	if !constraints.GetIncludesIrdmaDriver() {
		wantSystemConfig = proto.CloneOf(wantSystemConfig)
		wantSystemConfig.SetNics(slices.DeleteFunc(wantSystemConfig.GetNics(), func(nic *pb.NicExpectation) bool {
			return nic.GetType() == networkutils.NICTypeIRDMA
		}))
		// Filtering mdsIfaces removes IRDMA devices from gotSystemConfig because
		// thisSystemConfig only inspects interfaces in mdsIfaces (looked up by MAC)
		// rather than enumerating /sys/class/net. GCE metadata still reports
		// NICTypeIRDMA even when the guest lacks an IRDMA driver, so dropping them
		// here avoids probing them or reporting them as unexpected IDPF devices.
		mdsIfaces = slices.DeleteFunc(mdsIfaces, func(iface networkutils.NetworkInterface) bool {
			if iface.NICType == networkutils.NICTypeIRDMA {
				t.Logf("Skipping IRDMA interface %s: guest OS does not include an IRDMA driver", iface.MAC)
				return true
			}
			return false
		})
	}

	gotSystemConfig, err := thisSystemConfig(mdsIfaces)
	if err != nil {
		t.Fatalf("thisSystemConfig(mdsIfaces) = err: %v, want nil", err)
	}

	// Only assert the ring size if they're set in the expected config.
	for i, wantNic := range wantSystemConfig.GetNics() {
		if i >= len(gotSystemConfig.GetNics()) {
			break
		}
		gotNic := gotSystemConfig.GetNics()[i]
		if !wantNic.HasRxRingSize() {
			gotNic.ClearRxRingSize()
		}
		if !wantNic.HasTxRingSize() {
			gotNic.ClearTxRingSize()
		}
		if !wantNic.HasNumaNode() {
			gotNic.ClearNumaNode()
		}
	}

	if diff := cmp.Diff(wantSystemConfig, gotSystemConfig,
		protocmp.Transform(),
		protocmp.SortRepeatedFields(&pb.NicExpectation{}, "tx_queues"),
		protocmp.SortRepeatedFields(&pb.NicExpectation{}, "rx_queues"),
		protocmp.IgnoreFields(&pb.SystemConfig{}, "description", "machine_type", "guest_os_selector"),
	); diff != "" {
		t.Errorf("SystemConfig mismatch (-want +got):\n%s", diff)
	}
}

func TestMain(m *testing.M) {
	// We want to give some time for Guest Agent to come up and run configuration.
	// Ideally, we could wait on some explicit signal if one were to exist.
	time.Sleep(1 * time.Minute)
	os.Exit(m.Run())
}
