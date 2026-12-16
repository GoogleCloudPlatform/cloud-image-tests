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
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

type psInvocation struct {
	command  string
	extraEnv []string
}

type fakeClock struct {
	cur    time.Time
	sleeps []time.Duration
}

func newFakeClock() *fakeClock {
	return &fakeClock{cur: time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)}
}

func (f *fakeClock) now() time.Time {
	return f.cur
}

func (f *fakeClock) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.sleeps = append(f.sleeps, d)
	f.cur = f.cur.Add(d)
	return nil
}

func ipNetAddr(ip string) net.Addr {
	parsed := net.ParseIP(ip)
	mask := net.CIDRMask(32, 32)
	if parsed.To4() == nil {
		mask = net.CIDRMask(128, 128)
	}
	return &net.IPNet{IP: parsed, Mask: mask}
}

func newTestChecker(clock *fakeClock) *vipDriftChecker {
	return &vipDriftChecker{
		now:             clock.now,
		sleep:           clock.sleep,
		initialTimeout:  defaultInitialVIPTimeout,
		recoveryTimeout: defaultVIPRecoveryTimeout,
		routeTimeout:    defaultRouteCheckTimeout,
		pollInterval:    defaultVIPPollInterval,
		routeInterval:   defaultRoutePollInterval,
		removeAttempts:  defaultRemoveVIPAttempts,
	}
}

func TestWipeVIPHandler_MethodNotAllowed(t *testing.T) {
	methods := []string{http.MethodGet, http.MethodPut, http.MethodDelete}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			var verifyCalled, errCalled bool
			h := newWipeVIPHandler(
				t.Logf,
				func(error) { errCalled = true },
				func(context.Context) error { verifyCalled = true; return nil },
			)
			req := httptest.NewRequest(method, "/wipe-vip", nil)
			rec := httptest.NewRecorder()
			h(rec, req)

			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("wipeVIPHandler(%s /wipe-vip) status = %d, want %d", method, rec.Code, http.StatusMethodNotAllowed)
			}
			if verifyCalled {
				t.Errorf("wipeVIPHandler(%s /wipe-vip) called verify, want verify not called", method)
			}
			if errCalled {
				t.Errorf("wipeVIPHandler(%s /wipe-vip) called onErr, want onErr not called", method)
			}
		})
	}
}

func TestWipeVIPHandler_PostSuccess(t *testing.T) {
	var verifyCalled, errCalled bool
	h := newWipeVIPHandler(
		t.Logf,
		func(error) { errCalled = true },
		func(ctx context.Context) error {
			verifyCalled = true
			if ctx == nil {
				return errors.New("nil context")
			}
			return nil
		},
	)
	req := httptest.NewRequest(http.MethodPost, "/wipe-vip", nil)
	rec := httptest.NewRecorder()
	h(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("wipeVIPHandler(POST /wipe-vip) status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "ok" {
		t.Errorf("wipeVIPHandler(POST /wipe-vip) body = %q, want %q", got, "ok")
	}
	if !verifyCalled {
		t.Errorf("wipeVIPHandler(POST /wipe-vip) verifyCalled = false, want true")
	}
	if errCalled {
		t.Errorf("wipeVIPHandler(POST /wipe-vip) errCalled = true, want false")
	}
}

func TestWipeVIPHandler_PostFailure(t *testing.T) {
	wantErr := errors.New("VIP auto-recovery failed")
	var gotReportedErr error
	h := newWipeVIPHandler(
		t.Logf,
		func(err error) { gotReportedErr = err },
		func(context.Context) error { return wantErr },
	)
	req := httptest.NewRequest(http.MethodPost, "/wipe-vip", nil)
	rec := httptest.NewRecorder()
	h(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("wipeVIPHandler(POST /wipe-vip) status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != wantErr.Error() {
		t.Errorf("wipeVIPHandler(POST /wipe-vip) body = %q, want %q", got, wantErr.Error())
	}
	if !errors.Is(gotReportedErr, wantErr) {
		t.Errorf("wipeVIPHandler(POST /wipe-vip) onErr = %v, want %v", gotReportedErr, wantErr)
	}
}

func TestTriggerBackendVIPDriftRecovery_Success(t *testing.T) {
	var gotMethod, gotPath string
	mux := http.NewServeMux()
	mux.HandleFunc("/wipe-vip", newWipeVIPHandler(
		t.Logf,
		func(err error) { t.Errorf("unexpected onErr(%v)", err) },
		func(context.Context) error { return nil },
	))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	addr := srv.Listener.Addr().String()
	if err := triggerBackendVIPDriftRecovery(t.Context(), srv.Client(), addr); err != nil {
		t.Fatalf("triggerBackendVIPDriftRecovery(%q) unexpected error: %v", addr, err)
	}
	if gotMethod != http.MethodPost || gotPath != "/wipe-vip" {
		t.Errorf("triggerBackendVIPDriftRecovery(%q) sent %s %s, want POST /wipe-vip", addr, gotMethod, gotPath)
	}
}

func TestTriggerBackendVIPDriftRecovery_Errors(t *testing.T) {
	t.Run("non_200_response", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/wipe-vip", newWipeVIPHandler(
			t.Logf,
			nil,
			func(context.Context) error { return errors.New("timed out waiting for VIP") },
		))
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)

		addr := srv.Listener.Addr().String()
		err := triggerBackendVIPDriftRecovery(t.Context(), srv.Client(), addr)
		if err == nil {
			t.Fatalf("triggerBackendVIPDriftRecovery(%q) = nil error, want non-nil error", addr)
		}
		if !strings.Contains(err.Error(), "status 500") || !strings.Contains(err.Error(), "timed out waiting for VIP") {
			t.Errorf("triggerBackendVIPDriftRecovery(%q) error = %q, want status 500 and backend error text", addr, err)
		}
	})

	t.Run("context_canceled", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		addr := srv.Listener.Addr().String()
		err := triggerBackendVIPDriftRecovery(ctx, srv.Client(), addr)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("triggerBackendVIPDriftRecovery(%q) error = %v, want %v", addr, err, context.Canceled)
		}
	})

	t.Run("read_body_error", func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(errReader{err: errors.New("stream reset")}),
				}, nil
			}),
		}
		err := triggerBackendVIPDriftRecovery(t.Context(), client, "127.0.0.1:8080")
		if err == nil || !strings.Contains(err.Error(), "stream reset") {
			t.Errorf("triggerBackendVIPDriftRecovery() error = %v, want stream reset error", err)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type errReader struct {
	err error
}

func (r errReader) Read([]byte) (int, error) {
	return 0, r.err
}

func TestVIPDriftCheckerVerify_SuccessWithPollingAndRouteWait(t *testing.T) {
	clock := newFakeClock()
	addrSnapshots := [][]net.Addr{
		// Initial bind polls: first miss (includes non-IPNet and unrelated IPs), second hit.
		{&net.IPAddr{IP: net.ParseIP("10.1.2.100")}, ipNetAddr("10.1.2.10"), ipNetAddr("fe80::1")},
		{ipNetAddr("10.1.2.10"), ipNetAddr("10.1.2.100")},
		// Post-removal check: VIP is absent.
		{ipNetAddr("10.1.2.10")},
		// Recovery polls: two misses, then VIP re-bound.
		{ipNetAddr("10.1.2.10")},
		{ipNetAddr("10.1.2.10")},
		{ipNetAddr("10.1.2.10"), ipNetAddr("10.1.2.100")},
	}
	var addrIdx int
	var psCalls []psInvocation
	routeSnapshots := [][]string{
		{"not-a-prefix", "10.1.2.100/24", "10.1.2.101/32"},
		{"10.1.2.10/32", "10.1.2.100/32"},
	}
	var routeIdx int

	c := newTestChecker(clock)
	c.logf = t.Logf
	c.interfaceAddrs = func() ([]net.Addr, error) {
		snap := addrSnapshots[min(addrIdx, len(addrSnapshots)-1)]
		addrIdx++
		return snap, nil
	}
	c.runPowershell = func(_ context.Context, cmd string, extraEnv ...string) (int, string, string, error) {
		psCalls = append(psCalls, psInvocation{command: cmd, extraEnv: extraEnv})
		return 0, "", "", nil
	}
	c.routes = func(context.Context) ([]string, error) {
		snap := routeSnapshots[min(routeIdx, len(routeSnapshots)-1)]
		routeIdx++
		return snap, nil
	}

	if err := c.verify(t.Context(), l3IlbIP4Addr); err != nil {
		t.Fatalf("verify(%q) unexpected error: %v", l3IlbIP4Addr, err)
	}

	wantPS := []psInvocation{{
		command:  removeVIPPowershellCmd,
		extraEnv: []string{"CIT_VIP_ADDR=" + l3IlbIP4Addr},
	}}
	if diff := cmp.Diff(wantPS, psCalls, cmp.AllowUnexported(psInvocation{})); diff != "" {
		t.Errorf("verify(%q) PowerShell invocations mismatch (-want +got):\n%s", l3IlbIP4Addr, diff)
	}

	wantSleeps := []time.Duration{
		defaultVIPPollInterval,   // 1 initial bind miss
		defaultVIPPollInterval,   // recovery miss 1
		defaultVIPPollInterval,   // recovery miss 2
		defaultRoutePollInterval, // 1 route poll miss
	}
	if diff := cmp.Diff(wantSleeps, clock.sleeps); diff != "" {
		t.Errorf("verify(%q) poll sleeps mismatch (-want +got):\n%s", l3IlbIP4Addr, diff)
	}
}

func TestVIPDriftCheckerVerify_RetriesRemoveWhenStillBound(t *testing.T) {
	clock := newFakeClock()
	addrSnapshots := [][]net.Addr{
		{ipNetAddr(l3IlbIP4Addr)}, // initial bind
		{ipNetAddr(l3IlbIP4Addr)}, // still bound after attempt 1
		{ipNetAddr("10.1.2.10")},  // removed after attempt 2
		{ipNetAddr(l3IlbIP4Addr)}, // recovered
	}
	var addrIdx int
	var psCalls []psInvocation

	c := newTestChecker(clock)
	c.interfaceAddrs = func() ([]net.Addr, error) {
		snap := addrSnapshots[min(addrIdx, len(addrSnapshots)-1)]
		addrIdx++
		return snap, nil
	}
	c.runPowershell = func(_ context.Context, cmd string, extraEnv ...string) (int, string, string, error) {
		psCalls = append(psCalls, psInvocation{command: cmd, extraEnv: extraEnv})
		return 0, "", "", nil
	}
	c.routes = func(context.Context) ([]string, error) {
		return []string{l3IlbIP4Addr + "/32"}, nil
	}

	if err := c.verify(t.Context(), l3IlbIP4Addr); err != nil {
		t.Fatalf("verify(%q) unexpected error: %v", l3IlbIP4Addr, err)
	}
	if len(psCalls) != 2 {
		t.Errorf("verify(%q) PowerShell attempt count = %d, want 2", l3IlbIP4Addr, len(psCalls))
	}
}

func TestVIPDriftCheckerVerify_InvalidVIP(t *testing.T) {
	tests := []struct {
		name    string
		vip     string
		wantSub string
	}{
		{name: "malformed_ip", vip: "not-an-ip", wantSub: "invalid VIP"},
		{name: "ipv6_address", vip: "2001:db8::1", wantSub: "not an IPv4 address"},
		{name: "ipv4_mapped_ipv6", vip: "::ffff:10.1.2.100", wantSub: "not an IPv4 address"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeClock()
			c := newTestChecker(clock)
			c.interfaceAddrs = func() ([]net.Addr, error) {
				t.Errorf("interfaceAddrs should not be called for invalid VIP %q", tc.vip)
				return nil, nil
			}
			c.runPowershell = func(context.Context, string, ...string) (int, string, string, error) {
				t.Errorf("runPowershell should not be called for invalid VIP %q", tc.vip)
				return 0, "", "", nil
			}
			err := c.verify(t.Context(), tc.vip)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("verify(%q) error = %v, want substring %q", tc.vip, err, tc.wantSub)
			}
		})
	}
}

func TestVIPDriftCheckerVerify_Failures(t *testing.T) {
	tests := []struct {
		name           string
		interfaceAddrs func() ([]net.Addr, error)
		runPowershell  func(ctx context.Context, cmd string, extraEnv ...string) (int, string, string, error)
		routes         func(ctx context.Context) ([]string, error)
		wantErrSub     string
		wantPSCalls    int
	}{
		{
			name: "initial_bind_addr_error",
			interfaceAddrs: func() ([]net.Addr, error) {
				return nil, errors.New("netlink failed")
			},
			wantErrSub:  "initial VIP bind",
			wantPSCalls: 0,
		},
		{
			name: "initial_bind_timeout",
			interfaceAddrs: func() ([]net.Addr, error) {
				return []net.Addr{ipNetAddr("10.1.2.10")}, nil
			},
			wantErrSub:  "initial VIP bind: timed out",
			wantPSCalls: 0,
		},
		{
			name: "powershell_nonzero_exit",
			interfaceAddrs: func() ([]net.Addr, error) {
				return []net.Addr{ipNetAddr(l3IlbIP4Addr)}, nil
			},
			runPowershell: func(context.Context, string, ...string) (int, string, string, error) {
				return 1, "", "No matching MSFT_NetIPAddress", nil
			},
			wantErrSub:  "exit 1",
			wantPSCalls: 1,
		},
		{
			name: "powershell_exec_error",
			interfaceAddrs: func() ([]net.Addr, error) {
				return []net.Addr{ipNetAddr(l3IlbIP4Addr)}, nil
			},
			runPowershell: func(context.Context, string, ...string) (int, string, string, error) {
				return -1, "", "", errors.New("powershell not found")
			},
			wantErrSub:  "powershell not found",
			wantPSCalls: 1,
		},
		{
			name: "vip_still_bound_after_all_retries",
			interfaceAddrs: func() ([]net.Addr, error) {
				return []net.Addr{ipNetAddr(l3IlbIP4Addr)}, nil
			},
			runPowershell: func(context.Context, string, ...string) (int, string, string, error) {
				return 0, "", "", nil
			},
			wantErrSub:  "still bound immediately after Remove-NetIPAddress",
			wantPSCalls: defaultRemoveVIPAttempts,
		},
		{
			name: "recovery_timeout_after_wipe",
			interfaceAddrs: func() func() ([]net.Addr, error) {
				calls := 0
				return func() ([]net.Addr, error) {
					calls++
					if calls == 1 {
						return []net.Addr{ipNetAddr(l3IlbIP4Addr)}, nil
					}
					return []net.Addr{ipNetAddr("10.1.2.10")}, nil
				}
			}(),
			runPowershell: func(context.Context, string, ...string) (int, string, string, error) {
				return 0, "", "", nil
			},
			wantErrSub:  "VIP auto-recovery after wipe: timed out",
			wantPSCalls: 1,
		},
		{
			name: "route_lookup_error",
			interfaceAddrs: func() func() ([]net.Addr, error) {
				calls := 0
				return func() ([]net.Addr, error) {
					calls++
					if calls == 2 {
						return []net.Addr{ipNetAddr("10.1.2.10")}, nil
					}
					return []net.Addr{ipNetAddr(l3IlbIP4Addr)}, nil
				}
			}(),
			runPowershell: func(context.Context, string, ...string) (int, string, string, error) {
				return 0, "", "", nil
			},
			routes: func(context.Context) ([]string, error) {
				return nil, errors.New("Get-NetRoute failed")
			},
			wantErrSub:  "Get-NetRoute failed",
			wantPSCalls: 1,
		},
		{
			name: "route_missing_timeout",
			interfaceAddrs: func() func() ([]net.Addr, error) {
				calls := 0
				return func() ([]net.Addr, error) {
					calls++
					if calls == 2 {
						return []net.Addr{ipNetAddr("10.1.2.10")}, nil
					}
					return []net.Addr{ipNetAddr(l3IlbIP4Addr)}, nil
				}
			}(),
			runPowershell: func(context.Context, string, ...string) (int, string, string, error) {
				return 0, "", "", nil
			},
			routes: func(context.Context) ([]string, error) {
				return []string{l3IlbIP4Addr + "/24", "10.1.2.101/32"}, nil
			},
			wantErrSub:  "route for recovered VIP",
			wantPSCalls: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeClock()
			c := newTestChecker(clock)
			var psCount int
			c.interfaceAddrs = tc.interfaceAddrs
			c.runPowershell = func(ctx context.Context, cmd string, extraEnv ...string) (int, string, string, error) {
				psCount++
				if tc.runPowershell != nil {
					return tc.runPowershell(ctx, cmd, extraEnv...)
				}
				return 0, "", "", nil
			}
			c.routes = tc.routes

			err := c.verify(t.Context(), l3IlbIP4Addr)
			if err == nil || !strings.Contains(err.Error(), tc.wantErrSub) {
				t.Errorf("verify(%q) error = %v, want substring %q", l3IlbIP4Addr, err, tc.wantErrSub)
			}
			if psCount != tc.wantPSCalls {
				t.Errorf("verify(%q) PowerShell call count = %d, want %d", l3IlbIP4Addr, psCount, tc.wantPSCalls)
			}
		})
	}
}

func TestVIPDriftCheckerVerify_ContextCancellation(t *testing.T) {
	t.Run("during_initial_wait", func(t *testing.T) {
		clock := newFakeClock()
		ctx, cancel := context.WithCancel(t.Context())
		c := newTestChecker(clock)
		c.interfaceAddrs = func() ([]net.Addr, error) {
			cancel()
			return []net.Addr{ipNetAddr("10.1.2.10")}, nil
		}
		err := c.verify(ctx, l3IlbIP4Addr)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("verify(%q) error = %v, want %v", l3IlbIP4Addr, err, context.Canceled)
		}
	})

	t.Run("during_route_wait", func(t *testing.T) {
		clock := newFakeClock()
		ctx, cancel := context.WithCancel(t.Context())
		c := newTestChecker(clock)
		calls := 0
		c.interfaceAddrs = func() ([]net.Addr, error) {
			calls++
			if calls == 2 {
				return []net.Addr{ipNetAddr("10.1.2.10")}, nil
			}
			return []net.Addr{ipNetAddr(l3IlbIP4Addr)}, nil
		}
		c.runPowershell = func(context.Context, string, ...string) (int, string, string, error) {
			return 0, "", "", nil
		}
		c.routes = func(context.Context) ([]string, error) {
			cancel()
			return []string{"10.1.2.101/32"}, nil
		}
		err := c.verify(ctx, l3IlbIP4Addr)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("verify(%q) error = %v, want %v", l3IlbIP4Addr, err, context.Canceled)
		}
	})
}
