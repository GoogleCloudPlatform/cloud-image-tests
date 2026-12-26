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

package loadbalancer

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const (
	removeVIPPowershellCmd = "Remove-NetIPAddress -AddressFamily IPv4 -IPAddress $env:CIT_VIP_ADDR -Confirm:$false -ErrorAction Stop"

	defaultInitialVIPTimeout  = 90 * time.Second
	defaultVIPRecoveryTimeout = 120 * time.Second
	defaultRouteCheckTimeout  = 15 * time.Second
	defaultVIPPollInterval    = 3 * time.Second
	defaultRoutePollInterval  = 2 * time.Second
	defaultRemoveVIPAttempts  = 3
)

type vipDriftChecker struct {
	interfaceAddrs  func() ([]net.Addr, error)
	runPowershell   func(ctx context.Context, command string, extraEnv ...string) (exitCode int, stdout, stderr string, err error)
	routes          func(ctx context.Context) ([]string, error)
	logf            func(format string, args ...any)
	now             func() time.Time
	sleep           func(ctx context.Context, d time.Duration) error
	initialTimeout  time.Duration
	recoveryTimeout time.Duration
	routeTimeout    time.Duration
	pollInterval    time.Duration
	routeInterval   time.Duration
	removeAttempts  int
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *vipDriftChecker) log(format string, args ...any) {
	if c.logf != nil {
		c.logf(format, args...)
	}
}

func (c *vipDriftChecker) hasUnicastIP(vip string) (bool, error) {
	addrs, err := c.interfaceAddrs()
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

func (c *vipDriftChecker) waitForUnicastIP(ctx context.Context, vip string, timeout time.Duration) error {
	deadline := c.now().Add(timeout)
	for {
		present, err := c.hasUnicastIP(vip)
		if err != nil {
			return fmt.Errorf("checking unicast IP %s: %w", vip, err)
		}
		if present {
			return nil
		}
		if c.now().After(deadline) {
			return fmt.Errorf("timed out after %v waiting for unicast IP %s to be bound", timeout, vip)
		}
		if err := c.sleep(ctx, c.pollInterval); err != nil {
			return err
		}
	}
}

func (c *vipDriftChecker) verify(ctx context.Context, vip string) error {
	vipAddr, err := netip.ParseAddr(vip)
	if err != nil {
		return fmt.Errorf("invalid VIP %q: %w", vip, err)
	}
	if !vipAddr.Is4() {
		return fmt.Errorf("VIP %q is not an IPv4 address", vip)
	}
	vip = vipAddr.String()

	c.log("[%v] Waiting for initial binding of L3 ILB VIP %s", c.now(), vip)
	if err := c.waitForUnicastIP(ctx, vip, c.initialTimeout); err != nil {
		return fmt.Errorf("initial VIP bind: %w", err)
	}

	var removed bool
	for attempt := 1; attempt <= c.removeAttempts; attempt++ {
		c.log("[%v] Removing L3 ILB VIP %s via Remove-NetIPAddress (attempt %d/%d)", c.now(), vip, attempt, c.removeAttempts)
		exitCode, stdout, stderr, err := c.runPowershell(ctx, removeVIPPowershellCmd, "CIT_VIP_ADDR="+vip)
		if err != nil || exitCode != 0 {
			return fmt.Errorf("Remove-NetIPAddress(%s) failed (exit %d, err %v): stdout=%q stderr=%q", vip, exitCode, err, strings.TrimSpace(stdout), strings.TrimSpace(stderr))
		}
		present, err := c.hasUnicastIP(vip)
		if err != nil {
			return fmt.Errorf("checking VIP removal: %w", err)
		}
		if !present {
			removed = true
			break
		}
		c.log("[%v] VIP %s is still bound after Remove-NetIPAddress attempt %d/%d (guest agent may have re-bound during PowerShell exit); retrying", c.now(), vip, attempt, c.removeAttempts)
	}
	if !removed {
		return fmt.Errorf("VIP %s is still bound immediately after Remove-NetIPAddress", vip)
	}

	// Wait across at least one full 60s metadata hanging-GET poll cycle for the
	// guest agent to detect the missing VIP and re-bind it without a restart.
	c.log("[%v] Waiting up to %v for guest agent to automatically re-bind VIP %s", c.now(), c.recoveryTimeout, vip)
	if err := c.waitForUnicastIP(ctx, vip, c.recoveryTimeout); err != nil {
		return fmt.Errorf("VIP auto-recovery after wipe: %w", err)
	}
	c.log("[%v] Guest agent automatically re-bound L3 ILB VIP %s", c.now(), vip)

	routeDeadline := c.now().Add(c.routeTimeout)
	for {
		routes, err := c.routes(ctx)
		if err != nil {
			return fmt.Errorf("getting routes after VIP recovery: %w", err)
		}
		for _, r := range routes {
			prefix, err := netip.ParsePrefix(r)
			if err == nil && prefix.Addr().String() == vip && prefix.Bits() == 32 {
				c.log("[%v] Verified route %q present after VIP recovery", c.now(), r)
				return nil
			}
		}
		if c.now().After(routeDeadline) {
			return fmt.Errorf("route for recovered VIP %s not found in %v", vip, routes)
		}
		if err := c.sleep(ctx, c.routeInterval); err != nil {
			return err
		}
	}
}

func newWipeVIPHandler(logf func(string, ...any), onErr func(error), verify func(context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := verify(req.Context()); err != nil {
			if onErr != nil {
				onErr(err)
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if _, err := io.WriteString(w, "ok"); err != nil && logf != nil {
			logf("Failed to write /wipe-vip response: %v", err)
		}
	}
}

func triggerBackendVIPDriftRecovery(ctx context.Context, httpClient *http.Client, backendAddr string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://%s/wipe-vip", backendAddr), nil)
	if err != nil {
		return fmt.Errorf("creating /wipe-vip request to %s: %w", backendAddr, err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("Windows VIP drift recovery request to %s failed: %w", backendAddr, err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Windows VIP drift recovery on %s returned status %d (readErr=%v): %s", backendAddr, resp.StatusCode, readErr, strings.TrimSpace(string(body)))
	}
	if readErr != nil {
		return fmt.Errorf("reading /wipe-vip response from %s: %w", backendAddr, readErr)
	}
	return nil
}
