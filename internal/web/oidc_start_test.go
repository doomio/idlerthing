// idlerthing — a lightweight, self-hosted inventory for hosting services.
// Copyright (C) 2026 AlteredParadox
//
// This program is free software: you can redistribute it and/or modify it
// under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at your
// option) any later version.
//
// This program is distributed in the hope that it will be useful, but WITHOUT
// ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or
// FITNESS FOR A PARTICULAR PURPOSE. See the GNU Affero General Public License
// for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The 2026-12-25 cutover: a recreate whose tunnel DNS had not warmed up made
// discovery fatal, Restart=always repeated it, and idler.dcloud.one answered 502
// for a minute — while an inventory app with a working password login was
// perfectly capable of serving the whole time.

const unreachableDiscovery = "https://127.0.0.1:1/.well-known/openid-configuration"

func TestStartOIDCServesWhenTheIdPIsUnreachable(t *testing.T) {
	ts, _, s := newTestServerFull(t)
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.StartOIDC(ctx, "https://auth.example", unreachableDiscovery, "client", "secret", "https://idler.example", "pinned"); err != nil {
		t.Fatalf("unreachable IdP aborted startup: %v", err)
	}
	if s.currentOIDC() != nil {
		t.Fatal("SSO published without a discovery document")
	}
	if r, err := http.Get(ts.URL + "/auth/oidc/start"); err != nil {
		t.Fatal(err)
	} else {
		defer r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("SSO start with no provider: %d, want 404", r.StatusCode)
		}
	}
}

func TestStartOIDCStillRejectsConfigErrors(t *testing.T) {
	for _, tc := range []struct{ name, discoveryURL, subjects string }{
		{"discovery url is not https", "http://auth.example/.well-known/openid-configuration", "pinned"},
		{"discovery url is unparseable", "https://exa mple/x", "pinned"},
		{"subjects are not exact", unreachableDiscovery, " pinned"},
		{"subjects include an empty entry", unreachableDiscovery, "a,,"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, s := newTestServerFull(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := s.StartOIDC(ctx, "https://auth.example", tc.discoveryURL, "client", "secret", "https://idler.example", tc.subjects)
			if err == nil {
				t.Fatal("a configuration error was accepted as merely unreachable")
			}
			if oidcUnreachable(err) {
				t.Fatalf("a configuration error was classified as a network fault: %v", err)
			}
			if s.currentOIDC() != nil {
				t.Fatal("SSO published despite the error")
			}
		})
	}
}

func TestOIDCUnreachableSeparatesNetworkFromConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"dial failure", &url.Error{Op: "Get", URL: "https://auth.example", Err: errors.New("dial tcp: no route to host")}, true},
		{"deadline during dial", &url.Error{Op: "Get", URL: "https://auth.example", Err: context.DeadlineExceeded}, true},
		{"wrapped by the discovery helper", fmt.Errorf("error fetching document: %w", &url.Error{Op: "Get", URL: "https://auth.example", Err: errors.New("read: connection reset by peer")}), true},
		{"discovery url rejected", errors.New("OIDC discovery URL must be HTTPS"), false},
		{"issuer mismatch", errors.New("OIDC discovery issuer mismatch"), false},
		{"non-200 document", fmt.Errorf("OIDC discovery returned HTTP %d", 404), false},
		{"allowlist complaint", errors.New("OIDC subjects must be nonempty and exact"), false},
	} {
		if got := oidcUnreachable(tc.err); got != tc.want {
			t.Errorf("%s: oidcUnreachable(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}

func TestRetryOIDCPublishesWhenTheIdPRecovers(t *testing.T) {
	_, _, s := newTestServerFull(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan time.Time, 4)
	var waits []time.Duration
	attempts := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.retryOIDC(ctx, func(context.Context) (*oidcLogin, error) {
			attempts++
			if attempts < 2 {
				return nil, &url.Error{Op: "Get", URL: "https://auth.example", Err: errors.New("dial tcp: server is not ready")}
			}
			return &oidcLogin{subjects: map[string]struct{}{"pinned": {}}}, nil
		}, func(d time.Duration) <-chan time.Time {
			waits = append(waits, d)
			return wake
		})
	}()
	for i := 0; i < 2; i++ {
		select {
		case wake <- time.Now():
		case <-time.After(2 * time.Second):
			t.Fatal("retry loop is not waiting on the injected schedule")
		}
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("retry loop did not stop after a successful attempt")
	}
	if want := oidcRetryWaits[:2]; len(waits) != len(want) || waits[0] != want[0] || waits[1] != want[1] {
		t.Errorf("retry schedule %v, want the documented backoff %v", waits, want)
	}
	if s.currentOIDC() == nil {
		t.Fatal("discovery recovered but the SSO button stays hidden")
	}
}

func TestRetryOIDCStopsOnAConfigurationFault(t *testing.T) {
	_, _, s := newTestServerFull(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan time.Time, 1)
	attempts := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.retryOIDC(ctx, func(context.Context) (*oidcLogin, error) {
			attempts++
			return nil, errors.New("OIDC discovery issuer mismatch")
		}, func(time.Duration) <-chan time.Time { return wake })
	}()
	wake <- time.Now()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("retry loop kept retrying an answer the IdP already gave")
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
	if s.currentOIDC() != nil {
		t.Fatal("SSO published from a failed discovery")
	}
}

func TestRetryOIDCStopsWithTheProcess(t *testing.T) {
	_, _, s := newTestServerFull(t)
	ctx, cancel := context.WithCancel(context.Background())
	woke := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.retryOIDC(ctx, func(context.Context) (*oidcLogin, error) {
			return nil, &url.Error{Op: "Get", URL: "https://auth.example", Err: errors.New("dial tcp: refused")}
		}, func(time.Duration) <-chan time.Time {
			select {
			case woke <- struct{}{}:
			default:
			}
			// Nothing ever ticks this channel, so the context branch is the
			// only way out — which is the behaviour under test.
			return make(chan time.Time)
		})
	}()
	select {
	case <-woke:
	case <-time.After(2 * time.Second):
		t.Fatal("retry loop never waited for a retry")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("retry loop outlived its context")
	}
}

func TestOIDCLoginHidesSSOUntilDiscoveryCompletes(t *testing.T) {
	ts, _, s := newTestServerFull(t)
	defer ts.Close()
	if strings.Contains(loginPage(t, ts), "Sign in with SSO") {
		t.Fatal("login page offers SSO before a provider exists")
	}
	s.publishOIDC(&oidcLogin{subjects: map[string]struct{}{"pinned": {}}})
	if !strings.Contains(loginPage(t, ts), "Sign in with SSO") {
		t.Fatal("login page still hides SSO after discovery published a provider")
	}
}

func loginPage(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	r, err := http.Get(ts.URL + "/login")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
