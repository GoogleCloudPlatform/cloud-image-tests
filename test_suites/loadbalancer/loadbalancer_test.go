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

package loadbalancer

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"github.com/GoogleCloudPlatform/cloud-image-tests/utils"
	"google.golang.org/protobuf/proto"
)

var (
	client            = http.Client{Timeout: 5 * time.Second}
	setupFirewallOnce sync.Once
	setupFirewallErr  error
)

// TestMain raises -test.parallel from 1 to 2 so TestL3Client and TestL7Client
// run concurrently on 1-vCPU default shapes without starving L7's backend timeout.
func TestMain(m *testing.M) {
	flag.Parse()
	if f := flag.Lookup("test.parallel"); f != nil && f.Value.String() == "1" {
		if err := flag.Set("test.parallel", "2"); err != nil {
			fmt.Fprintf(os.Stderr, "failed to set test.parallel: %v\n", err)
		}
	}
	os.Exit(m.Run())
}

// These functions only exist to make test result names less ambiguous. L3 LBs
// create a route for the health check, so we check that here.
func TestL3Backend(t *testing.T) {
	runBackend(t, false)

	checkGuestAgentRoutes(utils.Context(t), t)
}

// L7 LBs do not create routes for the health check, so we don't need to check
// them here.
func TestL7Backend(t *testing.T) { runBackend(t, true) }

func setupFirewall(t *testing.T) {
	t.Helper()
	if utils.IsWindows() {
		setupFirewallOnce.Do(func() {
			out, err := utils.RunPowershellCmd(`New-NetFirewallRule -DisplayName 'open8080inbound' -LocalPort 8080 -Action Allow -Profile 'Public' -Protocol TCP -Direction Inbound`)
			if err != nil {
				setupFirewallErr = fmt.Errorf("allowing inbound traffic on port 8080: %s %s %v", out.Stdout, out.Stderr, err)
				return
			}
			out, err = utils.RunPowershellCmd(`New-NetFirewallRule -DisplayName 'open8080outbound' -LocalPort 8080 -Action Allow -Profile 'Public' -Protocol TCP -Direction Outbound`)
			if err != nil {
				setupFirewallErr = fmt.Errorf("allowing outbound traffic on port 8080: %s %s %v", out.Stdout, out.Stderr, err)
			}
		})
		if setupFirewallErr != nil {
			t.Fatal(setupFirewallErr)
		}
	}
}

func printDebugInfo(ctx context.Context, t *testing.T, skipTest bool) {
	t.Helper()
	t.Logf("[%v] Printing debug info, skipTest: %v", time.Now(), skipTest)
	defer func() {
		if skipTest {
			t.Skip("Skipping Load Balancer tests")
		}
	}()

	out, err := utils.GetRecursiveMetadata(ctx, "instance", "network-interfaces")
	if err != nil {
		t.Logf("[%v] Could not get network interfaces from metadata server: %s, err: %v", time.Now(), out, err)
		return
	}
	t.Logf("[%v] Network interfaces:\n %s", time.Now(), out)

	// Check if server is running.
	resp, err := client.Get("http://localhost:8080")
	if err != nil {
		t.Logf("[%v] Could not get response from localhost:8080: %v, err: %v", time.Now(), resp, err)
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Logf("[%v] Could not read response body: %s, err: %v", time.Now(), body, err)
		return
	}
	t.Logf("[%v] Response body:\n %s", time.Now(), body)
}

func shouldSkipOnTimeout(ctx context.Context, t *testing.T, isL7 bool) bool {
	if !isL7 {
		return false
	}
	t.Helper()
	img, err := utils.GetMetadata(ctx, "instance", "image")
	if err != nil {
		t.Logf("[%v] Could not get image from metadata server: %v", time.Now(), err)
		return false
	}
	t.Logf("[%v] Image running Load Balancer test: %q", time.Now(), img)
	if strings.Contains(img, "guest-agent") && isL7 {
		return true
	}
	return false
}

func runBackend(t *testing.T, isL7 bool) {
	ctx := utils.Context(t)
	backendTimeout := 12 * time.Minute
	if !isL7 && utils.IsWindows() {
		backendTimeout += 5 * time.Minute
	}
	tCtx, cancel := context.WithTimeout(ctx, backendTimeout)
	t.Cleanup(cancel)

	setupFirewall(t)
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("could not get hostname: %v", err)
	}
	mux := http.NewServeMux()
	srv := http.Server{
		Addr:    ":8080",
		Handler: mux,
	}

	var count int
	c := make(chan struct{})
	stop := make(chan struct{})

	t.Cleanup(func() {
		close(c)
		close(stop)
	})

	if !isL7 && utils.IsWindows() {
		mux.HandleFunc("/wipe-vip", func(w http.ResponseWriter, req *http.Request) {
			if req.Method != http.MethodPost {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if err := verifyWindowsVIPDriftRecovery(req.Context(), t, l3IlbIP4Addr); err != nil {
				t.Errorf("Windows VIP drift recovery failed: %v", err)
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if _, err := io.WriteString(w, "ok"); err != nil {
				t.Logf("Failed to write /wipe-vip response: %v", err)
			}
		})
	}

	mux.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
		if strings.Contains(req.Host, l3IlbIP4Addr) || strings.Contains(req.Host, l7IlbIP4Addr) {
			t.Logf("[%v] Received request from load balancer: %s", time.Now(), req.Host)
			c <- struct{}{}
		}
		body, err := io.ReadAll(req.Body)
		_, err2 := io.WriteString(w, host)
		if err2 != nil {
			t.Logf("Failed to write response: %v", err2)
		}
		if err == nil && string(body) == "stop" {
			stop <- struct{}{}
		}
	})
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			t.Errorf("Failed to serve http: %v", err)
		}
	}()
countloop:
	for {
		select {
		case <-c:
			count++
			t.Logf("[%v] Received %d requests through load balancer", time.Now(), count)
		case <-stop:
			t.Logf("[%v] Received stop signal", time.Now())
			break countloop
		case <-tCtx.Done():
			printDebugInfo(ctx, t, shouldSkipOnTimeout(ctx, t, isL7))
			break countloop
		}
	}
	t.Logf("[%v] Received %d requests through load balancer, shutting down server", time.Now(), count)
	srv.Shutdown(ctx)
	t.Logf("[%v] Server shutdown complete", time.Now())
	if count < 1 {
		t.Errorf("Receieved zero requests through load balancer")
	}
}

func getTargetWithTimeout(ctx context.Context, t *testing.T, target string, body string) (string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s/", target), strings.NewReader(body))
	if err != nil {
		t.Fatalf("failed to create http request to %s: %v", target, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err == io.EOF {
		err = nil
	}
	return string(respBody), err
}

func checkBackendsInLoadBalancer(ctx context.Context, t *testing.T, lbip string, isL7 bool) {
	shouldSkip := shouldSkipOnTimeout(ctx, t, isL7)
	var resp1, resp2 string
	for ctx.Err() == nil {
		time.Sleep(3 * time.Second) // Wait enough time for the health check and load balancer to update
		r, err := getTargetWithTimeout(ctx, t, lbip, "stop")
		if err != nil || r == "no healthy upstream" {
			t.Logf("[%v] Response from load balancer: %q, err: %v", time.Now(), r, err)
			continue
		}
		if resp1 == "" {
			resp1 = r
			t.Logf("[%v] Response from load balancer: %q", time.Now(), resp1)
			continue
		}
		resp2 = r
		t.Logf("[%v] Another response from load balancer: %q", time.Now(), resp2)
		break
	}
	if err := ctx.Err(); err != nil {
		if shouldSkip {
			t.Skip("Skipping checkBackendsInLoadBalancer after context expired")
		}
		t.Errorf("context expired before test completed: %v", err)
	}
	if resp1 == resp2 {
		t.Errorf("wanted different responses from both http requests, got %s for both", resp1)
	}
}

func waitForBackends(ctx context.Context, t *testing.T, backend1 string, backend2 string, isL7 bool) {
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("[%v] Stopping backends on test failure", time.Now())
			// Stop backends on failure in case we didn't make it that far
			getTargetWithTimeout(ctx, t, backend1, "stop")
			getTargetWithTimeout(ctx, t, backend2, "stop")
		}
	})

	shouldSkip := shouldSkipOnTimeout(ctx, t, isL7)
	wg := sync.WaitGroup{}

	wait := func(backend string) {
		for {
			if err := ctx.Err(); err != nil {
				if shouldSkip {
					t.Skip("Skipping waitForBackends after context expired")
				}
				t.Fatalf("test context expired before %s is serving: %v", backend, err)
			}
			// Wait for the backend to be ready to serve requests.
			time.Sleep(10 * time.Second)
			_, err := getTargetWithTimeout(ctx, t, backend, "")
			if err == nil {
				break
			}
			t.Logf("[%v] Waiting for %s to be serving, err: %v", time.Now(), backend, err)
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		wait(backend1)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		wait(backend2)
	}()

	wg.Wait()
	t.Logf("[%v] Backends %s and %s ready to serve requests", time.Now(), backend1, backend2)
}

func setupLoadBalancer(ctx context.Context, t *testing.T, lbType, backend1, backend2, lbip string) {
	waitFor := func(op *compute.Operation, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s failed with error: %v", op.Name(), err)
		}
		tCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		t.Logf("Waiting for %s to complete for max 10 minutes", op.Name())
		if err := op.Wait(tCtx); err != nil {
			t.Fatalf("%s failed with error: %v", op.Name(), err)
		}
	}
	zone, err := utils.GetMetadata(ctx, "instance", "zone")
	if err != nil {
		t.Fatalf("could not get zone: %v", err)
	}
	zone = path.Base(zone)
	project, err := utils.GetMetadata(ctx, "project", "project-id")
	if err != nil {
		t.Fatalf("could not get project: %v", err)
	}
	backend1, err = utils.GetRealVMName(ctx, backend1)
	if err != nil {
		t.Fatalf("could not get backend1 name: %v", err)
	}
	backend1, _, _ = strings.Cut(backend1, ".")
	backend2, err = utils.GetRealVMName(ctx, backend2)
	if err != nil {
		t.Fatalf("could not get backend2 name: %v", err)
	}
	backend2, _, _ = strings.Cut(backend2, ".")
	// TODO: implement all necessary steps in daisy to do this inside the test framework
	negClient, err := compute.NewNetworkEndpointGroupsRESTClient(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	backendServiceClient, err := compute.NewRegionBackendServicesRESTClient(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	healthCheckClient, err := compute.NewRegionHealthChecksRESTClient(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	urlMapsClient, err := compute.NewRegionUrlMapsRESTClient(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	httpProxyClient, err := compute.NewRegionTargetHttpProxiesRESTClient(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	networkClient, err := compute.NewNetworksRESTClient(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	forwardingRuleClient, err := compute.NewForwardingRulesRESTClient(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	zoneClient, err := compute.NewZonesRESTClient(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	zoneGetReq := &computepb.GetZoneRequest{
		Project: project,
		Zone:    zone,
	}
	zoneproto, err := zoneClient.Get(ctx, zoneGetReq)
	if err != nil {
		t.Fatalf("%v", err)
	}
	region := path.Base(*zoneproto.Region)
	instanceName, err := utils.GetInstanceName(ctx)
	if err != nil {
		t.Fatalf("%v", err)
	}
	network, err := utils.GetMetadata(ctx, "instance", "network-interfaces", "0", "network")
	if err != nil {
		t.Fatalf("%v", err)
	}
	network = path.Base(network)
	networkGetReq := &computepb.GetNetworkRequest{
		Project: project,
		Network: network,
	}
	networkproto, err := networkClient.Get(ctx, networkGetReq)
	if err != nil {
		t.Fatalf("%v", err)
	}
	var subnetwork string
	for _, subnetName := range networkproto.Subnetworks {
		if !strings.Contains(subnetName, "proxy") {
			subnetwork = subnetName
		}
	}
	network = *networkproto.SelfLink
	prefix := strings.ToLower(lbType) + "-" + instanceName
	negName := prefix + "-neg"
	healthCheckName := prefix + "-httphealthcheck"
	backendName := prefix + "-backend"
	urlMapName := prefix + "-urlmap"
	httpProxyName := prefix + "-httpproxy"
	forwardingRuleName := prefix + "-forwardingrule"

	t.Cleanup(func() {
		ctx := context.TODO() // we want to fire off attempts to clean up even if the test context has expired
		tryWait := func(op *compute.Operation, err error) {
			if err == nil {
				op.Wait(ctx)
			}
		}
		deleteFRReq := &computepb.DeleteForwardingRuleRequest{
			Project:        project,
			Region:         region,
			ForwardingRule: forwardingRuleName,
		}
		tryWait(forwardingRuleClient.Delete(ctx, deleteFRReq))
		if lbType == "L7" { // Clean up extra resources from L7 load balancers
			deleteHTTPProxyReq := &computepb.DeleteRegionTargetHttpProxyRequest{
				Project:         project,
				Region:          region,
				TargetHttpProxy: httpProxyName,
			}
			tryWait(httpProxyClient.Delete(ctx, deleteHTTPProxyReq))
			deleteURLMapReq := &computepb.DeleteRegionUrlMapRequest{
				Project: project,
				Region:  region,
				UrlMap:  urlMapName,
			}
			tryWait(urlMapsClient.Delete(ctx, deleteURLMapReq))
		}
		deleteBEReq := &computepb.DeleteRegionBackendServiceRequest{ // Delete backend
			Project:        project,
			Region:         region,
			BackendService: backendName,
		}
		tryWait(backendServiceClient.Delete(ctx, deleteBEReq))
		// Delete health check
		deleteHcReq := &computepb.DeleteRegionHealthCheckRequest{
			Project:     project,
			Region:      region,
			HealthCheck: healthCheckName,
		}
		healthCheckClient.Delete(ctx, deleteHcReq)
		deleteNegReq := &computepb.DeleteNetworkEndpointGroupRequest{ // delete NEG
			Project:              project,
			Zone:                 zone,
			NetworkEndpointGroup: negName,
		}
		negClient.Delete(ctx, deleteNegReq)

		negClient.Close()
		healthCheckClient.Close()
		urlMapsClient.Close()
		networkClient.Close()
		zoneClient.Close()
		httpProxyClient.Close()
		backendServiceClient.Close()
		forwardingRuleClient.Close()
	})

	switch lbType {
	case "L3":
		// Create network endpoint group in lbnet and lbsubnet with GCE_VM_IP type
		neg := &computepb.NetworkEndpointGroup{
			Name:                &negName,
			NetworkEndpointType: proto.String("GCE_VM_IP"),
			Network:             &network,
			Subnetwork:          &subnetwork,
		}
		insertNegReq := &computepb.InsertNetworkEndpointGroupRequest{
			Project:                      project,
			Zone:                         zone,
			NetworkEndpointGroupResource: neg,
		}
		waitFor(negClient.Insert(ctx, insertNegReq))
	case "L7":
		// Create network endpoint group in lbnet and lbsubnet with GCE_VM_IP_PORT type
		neg := &computepb.NetworkEndpointGroup{
			Name:                &negName,
			NetworkEndpointType: proto.String("GCE_VM_IP_PORT"),
			Network:             &network,
			Subnetwork:          &subnetwork,
			DefaultPort:         proto.Int32(8080),
		}
		insertNegReq := &computepb.InsertNetworkEndpointGroupRequest{
			Project:                      project,
			Zone:                         zone,
			NetworkEndpointGroupResource: neg,
		}
		waitFor(negClient.Insert(ctx, insertNegReq))
	}

	// Add instance endpoints of backend1 and backend2 to NEG
	backendsRes := &computepb.NetworkEndpointGroupsAttachEndpointsRequest{
		NetworkEndpoints: []*computepb.NetworkEndpoint{
			{Instance: proto.String(fmt.Sprintf("projects/%s/zones/%s/instances/%s", project, zone, backend1))},
			{Instance: proto.String(fmt.Sprintf("projects/%s/zones/%s/instances/%s", project, zone, backend2))},
		},
	}
	addBackendsReq := &computepb.AttachNetworkEndpointsNetworkEndpointGroupRequest{
		NetworkEndpointGroup: negName,
		NetworkEndpointGroupsAttachEndpointsRequestResource: backendsRes,
		Project: project,
		Zone:    zone,
	}
	waitFor(negClient.AttachNetworkEndpoints(ctx, addBackendsReq))
	// Create http health on port 8080
	httpHc := &computepb.HTTPHealthCheck{
		PortSpecification: proto.String("USE_FIXED_PORT"),
		Port:              proto.Int32(8080),
	}
	hcRes := &computepb.HealthCheck{
		CheckIntervalSec: proto.Int32(1),
		TimeoutSec:       proto.Int32(1),
		Name:             &healthCheckName,
		HttpHealthCheck:  httpHc,
		Type:             proto.String("HTTP"),
	}
	insertHealthCheckReq := &computepb.InsertRegionHealthCheckRequest{
		Project:             project,
		HealthCheckResource: hcRes,
		Region:              region,
	}
	waitFor(healthCheckClient.Insert(ctx, insertHealthCheckReq))

	switch lbType {
	case "L3":
		// Create INTERNAL tcp backend service with health check
		backendService := &computepb.BackendService{
			HealthChecks: []string{fmt.Sprintf("projects/%s/regions/%s/healthChecks/%s", project, region, healthCheckName)},
			Backends: []*computepb.Backend{
				{Group: proto.String(fmt.Sprintf("https://www.googleapis.com/compute/v1/projects/%s/zones/%s/networkEndpointGroups/%s", project, zone, negName))},
			},
			Name:                &backendName,
			LoadBalancingScheme: proto.String("INTERNAL"),
			Protocol:            proto.String("TCP"),
		}
		backendInsertReq := &computepb.InsertRegionBackendServiceRequest{
			Project:                project,
			BackendServiceResource: backendService,
			Region:                 region,
		}
		waitFor(backendServiceClient.Insert(ctx, backendInsertReq))

		// Create forwarding rule to send traffic to to the load balancer
		forwardingRule := &computepb.ForwardingRule{
			LoadBalancingScheme: proto.String("INTERNAL"),
			Network:             &network,
			Subnetwork:          &subnetwork,
			BackendService:      proto.String(fmt.Sprintf("projects/%s/regions/%s/backendServices/%s", project, region, backendName)),
			IPAddress:           &lbip,
			IPProtocol:          proto.String("TCP"),
			Ports:               []string{"8080"},
			Name:                &forwardingRuleName,
		}
		forwardingRuleReq := &computepb.InsertForwardingRuleRequest{
			Project:                project,
			Region:                 region,
			ForwardingRuleResource: forwardingRule,
		}
		waitFor(forwardingRuleClient.Insert(ctx, forwardingRuleReq))
	case "L7":
		// Create INTERNAL_MANAGED http backend service with health check
		backendService := &computepb.BackendService{
			HealthChecks: []string{fmt.Sprintf("projects/%s/regions/%s/healthChecks/%s", project, region, healthCheckName)},
			Backends: []*computepb.Backend{
				{
					Group:              proto.String(fmt.Sprintf("https://www.googleapis.com/compute/v1/projects/%s/zones/%s/networkEndpointGroups/%s", project, zone, negName)),
					BalancingMode:      proto.String("RATE"),
					MaxRatePerEndpoint: proto.Float32(512),
				},
			},
			Name:                &backendName,
			LoadBalancingScheme: proto.String("INTERNAL_MANAGED"),
			Protocol:            proto.String("HTTP"),
		}
		backendInsertReq := &computepb.InsertRegionBackendServiceRequest{
			Project:                project,
			BackendServiceResource: backendService,
			Region:                 region,
		}
		waitFor(backendServiceClient.Insert(ctx, backendInsertReq))

		// Create URL map to route requests to the backend
		insertURLMapReq := &computepb.InsertRegionUrlMapRequest{
			Project: project,
			Region:  region,
			UrlMapResource: &computepb.UrlMap{
				Name:           &urlMapName,
				DefaultService: proto.String(fmt.Sprintf("projects/%s/regions/%s/backendServices/%s", project, region, backendName)),
			},
		}
		waitFor(urlMapsClient.Insert(ctx, insertURLMapReq))

		// Create http proxy to route requests to the url map
		proxyInsertReq := &computepb.InsertRegionTargetHttpProxyRequest{
			Project: project,
			Region:  region,
			TargetHttpProxyResource: &computepb.TargetHttpProxy{
				Name:   &httpProxyName,
				UrlMap: proto.String(fmt.Sprintf("projects/%s/regions/%s/urlMaps/%s", project, region, urlMapName)),
			},
		}
		waitFor(httpProxyClient.Insert(ctx, proxyInsertReq))

		// Create forwarding rule to send traffic to to the proxy
		forwardingRule := &computepb.ForwardingRule{
			LoadBalancingScheme: proto.String("INTERNAL_MANAGED"),
			Network:             &network,
			Subnetwork:          &subnetwork,
			Target:              proto.String(fmt.Sprintf("projects/%s/regions/%s/targetHttpProxies/%s", project, region, httpProxyName)),
			IPAddress:           &lbip,
			IPProtocol:          proto.String("TCP"),
			PortRange:           proto.String("8080"),
			Name:                &forwardingRuleName,
		}
		forwardingRuleReq := &computepb.InsertForwardingRuleRequest{
			Project:                project,
			Region:                 region,
			ForwardingRuleResource: forwardingRule,
		}
		waitFor(forwardingRuleClient.Insert(ctx, forwardingRuleReq))
	}
}

func checkGuestAgentRoutes(ctx context.Context, t *testing.T) {
	t.Helper()

	iface, err := utils.GetInterface(ctx, 0)
	if err != nil {
		t.Fatalf("Failed to get interface: %v", err)
	}
	routes, err := utils.GetGoogleRoutes(ctx, t, iface)
	if err != nil {
		t.Fatalf("Failed to get routes from guest agent: %v", err)
	}
	t.Logf("Routes from guest agent: %v", routes)

	if len(routes) == 0 {
		t.Fatalf("No routes found from guest agent")
	}

	var foundRoute bool
	for _, route := range routes {
		if !strings.Contains(route, l3IlbIP4Addr) {
			continue
		}
		if foundRoute {
			break
		}
		foundRoute = true
		prefix, err := netip.ParsePrefix(route)
		if err != nil {
			// Without the prefix, we can safely assume it's /32 on Linux.
			if runtime.GOOS == "linux" {
				t.Logf("Linux defaults to /32 prefix for routes if missing.")
				break
			}
			t.Errorf("Failed to parse route %q: %v", route, err)
		}
		if prefix.Addr().Is4() && prefix.Bits() != 32 {
			t.Errorf("IPv4 route prefix length is %d, want 32", prefix.Bits())
		} else if prefix.Addr().Is6() && prefix.Bits() != 128 {
			t.Errorf("IPv6 route prefix length is %d, want 128", prefix.Bits())
		}
	}
	if !foundRoute {
		t.Errorf("No route found for ILB IP %q in guest agent routes %v", l3IlbIP4Addr, routes)
	}
}

func TestL3Client(t *testing.T) {
	t.Parallel()
	ctx := utils.Context(t)
	setupFirewall(t)

	tCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	t.Cleanup(cancel)
	waitForBackends(tCtx, t, l3backendVM1IP4addr+":8080", l3backendVM2IP4addr+":8080", false)

	setupLoadBalancer(ctx, t, "L3", "l3backend1", "l3backend2", l3IlbIP4Addr)

	if utils.IsWindows() {
		verifyBackendVIPDriftRecovery(ctx, t, l3backendVM1IP4addr+":8080")
	}

	tCtx2, cancel2 := context.WithTimeout(ctx, 10*time.Minute)
	t.Cleanup(cancel2)
	checkBackendsInLoadBalancer(tCtx2, t, l3IlbIP4Addr+":8080", false)
}

func hasUnicastIP(vip string) (bool, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false, err
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if ok && ipNet.IP.String() == vip {
			return true, nil
		}
	}
	return false, nil
}

func waitForUnicastIP(ctx context.Context, vip string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		present, err := hasUnicastIP(vip)
		if err != nil {
			return fmt.Errorf("checking unicast IP %s: %w", vip, err)
		}
		if present {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %v waiting for unicast IP %s to be bound", timeout, vip)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func verifyWindowsVIPDriftRecovery(ctx context.Context, t *testing.T, vip string) error {
	t.Helper()
	vipAddr, err := netip.ParseAddr(vip)
	if err != nil {
		return fmt.Errorf("invalid VIP %q: %w", vip, err)
	}
	if !vipAddr.Is4() {
		return fmt.Errorf("VIP %q is not an IPv4 address", vip)
	}
	vip = vipAddr.String()

	t.Logf("[%v] Waiting for initial binding of L3 ILB VIP %s", time.Now(), vip)
	if err := waitForUnicastIP(ctx, vip, 90*time.Second); err != nil {
		return fmt.Errorf("initial VIP bind: %w", err)
	}

	const removeCmd = "Remove-NetIPAddress -AddressFamily IPv4 -IPAddress $env:CIT_VIP_ADDR -Confirm:$false -ErrorAction Stop"
	var removed bool
	for attempt := 1; attempt <= 3; attempt++ {
		t.Logf("[%v] Removing L3 ILB VIP %s via Remove-NetIPAddress (attempt %d/3)", time.Now(), vip, attempt)
		status, err := utils.RunPowershellCmdWithEnv(ctx, removeCmd, "CIT_VIP_ADDR="+vip)
		if err != nil || status.Exitcode != 0 {
			return fmt.Errorf("Remove-NetIPAddress(%s) failed (exit %d, err %v): stdout=%q stderr=%q", vip, status.Exitcode, err, strings.TrimSpace(status.Stdout), strings.TrimSpace(status.Stderr))
		}
		present, err := hasUnicastIP(vip)
		if err != nil {
			return fmt.Errorf("checking VIP removal: %w", err)
		}
		if !present {
			removed = true
			break
		}
		t.Logf("[%v] VIP %s is still bound after Remove-NetIPAddress attempt %d/3 (guest agent may have re-bound during PowerShell exit); retrying", time.Now(), vip, attempt)
	}
	if !removed {
		return fmt.Errorf("VIP %s is still bound immediately after Remove-NetIPAddress", vip)
	}

	// Wait across at least one full 60s metadata hanging-GET poll cycle for the
	// guest agent to detect the missing VIP and re-bind it without a restart.
	t.Logf("[%v] Waiting up to 120s for guest agent to automatically re-bind VIP %s", time.Now(), vip)
	if err := waitForUnicastIP(ctx, vip, 120*time.Second); err != nil {
		return fmt.Errorf("VIP auto-recovery after wipe: %w", err)
	}
	t.Logf("[%v] Guest agent automatically re-bound L3 ILB VIP %s", time.Now(), vip)

	iface, err := utils.GetInterface(ctx, 0)
	if err != nil {
		return fmt.Errorf("getting primary interface after VIP recovery: %w", err)
	}
	routeDeadline := time.Now().Add(15 * time.Second)
	for {
		routes, err := utils.GetGoogleRoutes(ctx, t, iface)
		if err != nil {
			return fmt.Errorf("getting routes after VIP recovery: %w", err)
		}
		for _, r := range routes {
			prefix, err := netip.ParsePrefix(r)
			if err == nil && prefix.Addr().String() == vip && prefix.Bits() == 32 {
				t.Logf("[%v] Verified route %q present after VIP recovery", time.Now(), r)
				return nil
			}
		}
		if time.Now().After(routeDeadline) {
			return fmt.Errorf("route for recovered VIP %s not found in %v", vip, routes)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func verifyBackendVIPDriftRecovery(ctx context.Context, t *testing.T, backendAddr string) {
	t.Helper()
	tCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	driftClient := &http.Client{}
	req, err := http.NewRequestWithContext(tCtx, http.MethodPost, fmt.Sprintf("http://%s/wipe-vip", backendAddr), nil)
	if err != nil {
		t.Fatalf("failed to create /wipe-vip request to %s: %v", backendAddr, err)
	}
	resp, err := driftClient.Do(req)
	if err != nil {
		t.Fatalf("Windows VIP drift recovery request to %s failed: %v", backendAddr, err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Windows VIP drift recovery on %s returned status %d (readErr=%v): %s", backendAddr, resp.StatusCode, readErr, strings.TrimSpace(string(body)))
	}
	if readErr != nil {
		t.Fatalf("reading /wipe-vip response from %s: %v", backendAddr, readErr)
	}
	t.Logf("[%v] Windows VIP drift recovery verified on backend %s", time.Now(), backendAddr)
}

func TestL7Client(t *testing.T) {
	t.Parallel()
	ctx := utils.Context(t)
	setupFirewall(t)

	tCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	t.Cleanup(cancel)
	waitForBackends(tCtx, t, l7backendVM1IP4addr+":8080", l7backendVM2IP4addr+":8080", true)

	setupLoadBalancer(ctx, t, "L7", "l7backend1", "l7backend2", l7IlbIP4Addr)

	tCtx2, cancel2 := context.WithTimeout(ctx, 10*time.Minute)
	t.Cleanup(cancel2)
	checkBackendsInLoadBalancer(tCtx2, t, l7IlbIP4Addr+":8080", true)
}
