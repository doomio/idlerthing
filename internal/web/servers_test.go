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
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// postForm posts a form with the session CSRF token and returns the response.
func postForm(t *testing.T, client *http.Client, ts *httptest.Server, path string, vals url.Values) *http.Response {
	t.Helper()
	if vals.Get("csrf_token") == "" {
		vals.Set("csrf_token", sessionCSRF(t, client, ts))
	}
	resp, err := client.PostForm(ts.URL+path, vals)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

func authedClient(t *testing.T, ts *httptest.Server) *http.Client {
	t.Helper()
	client := newClient(t)
	resp := login(t, client, ts, testPassword)
	resp.Body.Close()
	return client
}

func createServer(t *testing.T, client *http.Client, ts *httptest.Server, hostname string) {
	t.Helper()
	resp := postForm(t, client, ts, "/servers", url.Values{
		"hostname":        {hostname},
		"server_type":     {"1"},
		"active":          {"on"},
		"ram_as_mb":       {"2048"},
		"price":           {"10"},
		"currency":        {"USD"},
		"term":            {"1"},
		"disk1_size":      {"50"},
		"disk1_size_unit": {"GB"},
		"disk1_media":     {"NVMe"},
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		body := readBody(t, resp)
		t.Fatalf("create server %s: expected 303, got %d: %s", hostname, resp.StatusCode, body[:min(300, len(body))])
	}
}

// TestListSortPersists verifies that choosing a sort on a list page saves
// it per user, so bare revisits and tab switches keep the same sort.
func TestListSortPersists(t *testing.T) {
	ts, database := newTestServer(t)
	client := authedClient(t, ts)
	createServer(t, client, ts, "sort-01")

	// Explicit sort: saved to user_prefs.
	resp, err := client.Get(ts.URL + "/servers?sort=price&dir=desc")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var v string
	if err := database.QueryRow(
		"SELECT value FROM user_prefs WHERE key = 'sort_servers'").Scan(&v); err != nil || v != "price,desc" {
		t.Fatalf("expected saved sort 'price,desc', got %q (%v)", v, err)
	}

	// Bare revisit: sort indicator shows price desc (sorted class + ↓ arrow).
	resp, err = client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, `sorted`) || !strings.Contains(body, "↓") {
		t.Fatal("bare /servers should keep the saved price-desc sort")
	}
	// Tab switch (no sort params) keeps it too.
	resp, err = client.Get(ts.URL + "/servers?status=all")
	if err != nil {
		t.Fatal(err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, `sorted`) || !strings.Contains(body, "↓") {
		t.Fatal("tab switch should keep the saved sort")
	}

	// Generic list (shared): same machinery.
	resp, err = client.Get(ts.URL + "/shared?sort=provider&dir=desc")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if err := database.QueryRow(
		"SELECT value FROM user_prefs WHERE key = 'sort_shared'").Scan(&v); err != nil || v != "provider,desc" {
		t.Fatalf("expected saved sort 'provider,desc', got %q (%v)", v, err)
	}

	// Create one shared service so the table (and its headers) render.
	resp = postForm(t, client, ts, "/shared", url.Values{
		"main_domain": {"sort-test.example.com"}, "active": {"on"},
	})
	resp.Body.Close()

	resp, err = client.Get(ts.URL + "/shared")
	if err != nil {
		t.Fatal(err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, `sorted`) || !strings.Contains(body, "↓") {
		t.Fatal("bare /shared should keep the saved sort")
	}
}

// TestCostTotalsExcludeInactive verifies monthly/yearly totals (list page
// and dashboard) only count active services with active pricings.
func TestCostTotalsExcludeInactive(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	createServer(t, client, ts, "active-01") // $10/mo active

	// Inactive server with an expensive pricing attached ($100/mo).
	resp := postForm(t, client, ts, "/servers", url.Values{
		"hostname":    {"inactive-01"},
		"server_type": {"1"},
		"ram_as_mb":   {"2048"},
		"price":       {"100"},
		"currency":    {"USD"},
		"term":        {"1"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create inactive server: expected 303, got %d", resp.StatusCode)
	}

	// Servers list: only the active server's cost counts.
	resp, err := client.Get(ts.URL + "/servers?status=all")
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "$10.00/mo") || !strings.Contains(body, "$120.00/yr") {
		t.Fatal("list totals should only count the active server ($10.00/mo, $120.00/yr)")
	}
	if strings.Contains(body, "$110.00/mo") {
		t.Fatal("list totals must exclude inactive services")
	}

	// Dashboard: same.
	resp, err = client.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "$10.00/mo") || !strings.Contains(body, "$120.00/yr") {
		t.Fatal("dashboard totals should only count the active server")
	}
	if strings.Contains(body, "$110.00/mo") {
		t.Fatal("dashboard totals must exclude inactive services")
	}
}

func TestServerCreateAppearsInList(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	createServer(t, client, ts, "web-01.example.com")

	resp, err := client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatalf("GET /servers: %v", err)
	}
	defer resp.Body.Close()
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	for _, want := range []string{"web-01.example.com", "KVM", "$10.00/mo", "$120.00/yr", "2 GB", "50 GB", "NVMe"} {
		if !strings.Contains(body, want) {
			t.Fatalf("list should contain %q", want)
		}
	}
}

func TestServerCreateValidationError(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	resp := postForm(t, client, ts, "/servers", url.Values{
		"hostname": {""},
		"price":    {"-5"},
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 re-render, got %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if !strings.Contains(body, "Hostname is required") {
		t.Fatal("expected hostname validation error")
	}
}

func TestServerSearchAndSort(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	createServer(t, client, ts, "alpha-srv")
	createServer(t, client, ts, "beta-srv")

	// Drain the create flash so the banner can't pollute assertions.
	drain, err := client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatalf("GET /servers: %v", err)
	}
	drain.Body.Close()

	// Search filters.
	resp, err := client.Get(ts.URL + "/servers?status=all&q=alpha")
	if err != nil {
		t.Fatalf("GET /servers?q=: %v", err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "alpha-srv") || strings.Contains(body, "beta-srv") {
		t.Fatal("search did not filter")
	}

	// Sort by hostname desc reverses order.
	resp, err = client.Get(ts.URL + "/servers?status=all&sort=hostname&dir=desc")
	if err != nil {
		t.Fatalf("GET /servers?sort: %v", err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	if strings.Index(body, "beta-srv") > strings.Index(body, "alpha-srv") {
		t.Fatal("hostname desc sort wrong order")
	}

	// Bogus sort param doesn't break.
	resp, err = client.Get(ts.URL + "/servers?sort=nonsense&dir=desc")
	if err != nil {
		t.Fatalf("GET bogus sort: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on bogus sort, got %d", resp.StatusCode)
	}
}

// TestListToolbarHoldsNoStaleState guards the htmx contract on the list
// pages: table swaps replace only #<base>-table-wrap, so any state a
// toolbar request fails to re-send went stale after a tab, sort or search
// swap. The two pages solve it differently and both are pinned here:
//
//   - /servers (sortable-columns toolbar): sort/dir live server-side in a
//     per-user pref and are deliberately absent from tab and search URLs —
//     a URL that re-sent them could only ever carry the value baked at page
//     render, silently reverting a sort the user chose since. Tabs navigate
//     fully so the toolbar itself never survives a status change, and the
//     search input carries exactly the one state it can know is current:
//     status. Sortable headers live inside the swapped table, so their URLs
//     are rebuilt on every swap and must carry status, sort and dir.
//   - /shared keeps the older contract: tabs navigate fully, and the search
//     box sits in a GET form that carries status as a field — the same form
//     is the no-JS fallback.
func TestListToolbarHoldsNoStaleState(t *testing.T) {
	ts, db := newTestServer(t)
	client := authedClient(t, ts)

	resp, err := client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatalf("GET /servers: %v", err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /servers: %d", resp.StatusCode)
	}
	toolbar := toolbarHTML(t, body, "/servers")
	for _, pill := range strings.Split(toolbar, `<a class="pill`)[1:] {
		if strings.Contains(pill[:strings.IndexByte(pill, '>')], `hx-get=`) {
			t.Error("/servers: tab pills must navigate fully, not htmx-swap (the toolbar is not re-rendered by a table swap)")
		}
	}
	if !strings.Contains(toolbar, `<a class="pill" href="/servers?`) {
		t.Error("/servers: tab pills must keep their state-carrying href")
	}
	search := strings.Index(toolbar, `<input type="search" name="q"`)
	if search < 0 {
		t.Fatal("/servers: search input not found in toolbar")
	}
	tag := toolbar[search : search+strings.Index(toolbar[search:], `>`)]
	if !strings.Contains(tag, `hx-get="/servers?status=`) || strings.Contains(tag, `sort=`) || strings.Contains(tag, `dir=`) {
		t.Errorf("/servers: search input must carry status only (sort/dir resolve from the saved pref), got %q", tag)
	}
	// Sortable headers render inside the swapped table: their URLs must be
	// state-complete, because a swap rebuilds them from the current render.
	table := body[strings.Index(body, `<div id="server-table-wrap">`):]
	for _, u := range htmxGets(table, "/servers?") {
		for _, param := range []string{"status=", "sort=", "dir="} {
			if !strings.Contains(u, param) {
				t.Errorf("/servers: table swap URL %q is missing %s", u, param)
			}
		}
	}

	// Behavioral half: a sort chosen on the list must survive a tab switch.
	resp, err = client.Get(ts.URL + "/servers?sort=price&dir=asc")
	if err != nil {
		t.Fatalf("GET /servers?sort=price: %v", err)
	}
	resp.Body.Close()
	resp, err = client.Get(ts.URL + "/servers?status=all")
	if err != nil {
		t.Fatalf("GET /servers?status=all: %v", err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	var pref string
	if err := db.QueryRow(
		"SELECT value FROM user_prefs WHERE key = 'sort_servers'").Scan(&pref); err != nil {
		t.Fatalf("read sort pref: %v", err)
	}
	if pref != "price,asc" {
		t.Errorf("sort pref after sort-then-tab = %q, want price,asc (tab switch must not reset the persisted sort)", pref)
	}

	for _, page := range []string{"/shared"} {
		resp, err := client.Get(ts.URL + page)
		if err != nil {
			t.Fatalf("GET %s: %v", page, err)
		}
		body := readBody(t, resp)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", page, resp.StatusCode)
		}
		if !strings.Contains(body, `<form class="search-form" method="get" action="`+page+`">`) {
			t.Errorf("%s: search input must sit in a GET form (no-JS fallback)", page)
		}
		if !strings.Contains(body, `<input type="hidden" name="status" value="active">`) {
			t.Errorf("%s: search form must carry the current status as a field", page)
		}
		if !strings.Contains(body, `<a class="pill" href="`+page+`?status=all">All</a>`) {
			t.Errorf("%s: tab links should be plain navigation, not htmx swaps", page)
		}
		if strings.Contains(toolbarHTML(t, body, page), `hx-get="`+page+`?`) {
			t.Errorf("%s: toolbar hx-get must not embed query params (stale after swaps)", page)
		}
	}
}

// toolbarHTML returns the page's toolbar region (from list-controls to the
// first swapped content div) so tests can assert on it without parsing HTML.
func toolbarHTML(t *testing.T, body, base string) string {
	t.Helper()
	start := strings.Index(body, `<div class="list-controls">`)
	if start < 0 {
		t.Fatalf("%s: no list-controls toolbar found", base)
	}
	rel := strings.Index(body[start:], `<div id="`)
	if rel < 0 {
		t.Fatalf("%s: toolbar never ends", base)
	}
	return body[start : start+rel]
}

// htmxGets returns every hx-get URL in s that has the given prefix.
func htmxGets(s, prefix string) []string {
	var out []string
	for _, u := range strings.Split(s, `hx-get="`)[1:] {
		if i := strings.IndexByte(u, '"'); i >= 0 && strings.HasPrefix(u[:i], prefix) {
			out = append(out, u[:i])
		}
	}
	return out
}

func TestServerEditAndDelete(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)
	createServer(t, client, ts, "edit-me")

	// Edit page pre-fills.
	resp, err := client.Get(ts.URL + "/servers/1/edit")
	if err != nil {
		t.Fatalf("GET edit: %v", err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, `value="edit-me"`) {
		t.Fatal("edit form not pre-filled")
	}

	// Update renames.
	resp = postForm(t, client, ts, "/servers/1/update", url.Values{
		"hostname":    {"renamed"},
		"server_type": {"3"},
		"active":      {"on"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d", resp.StatusCode)
	}
	resp, err = client.Get(ts.URL + "/servers/1")
	if err != nil {
		t.Fatalf("GET detail: %v", err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "renamed") || !strings.Contains(body, "DEDI") {
		t.Fatal("update not reflected on detail page")
	}

	// Delete removes it.
	resp = postForm(t, client, ts, "/servers/1/delete", url.Values{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303 on delete, got %d", resp.StatusCode)
	}
	resp, err = client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatalf("GET /servers: %v", err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	if strings.Contains(body, "renamed") {
		t.Fatal("server not deleted")
	}
}

func TestCatalogCRUDAndInUseFlash(t *testing.T) {
	ts, _ := newTestServer(t)
	client := authedClient(t, ts)

	// Create.
	resp := postForm(t, client, ts, "/catalogs/providers", url.Values{"name": {"Hetzner"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d", resp.StatusCode)
	}

	// Appears in list.
	resp, err := client.Get(ts.URL + "/catalogs/providers")
	if err != nil {
		t.Fatalf("GET /catalogs/providers: %v", err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "Hetzner") {
		t.Fatal("provider not listed")
	}

	// Attach a server → delete refused.
	createServer(t, client, ts, "uses-provider")
	resp = postForm(t, client, ts, "/servers/1/update", url.Values{
		"hostname": {"uses-provider"}, "server_type": {"1"}, "active": {"on"},
		"provider_id": {"1"},
	})
	resp.Body.Close()

	resp = postForm(t, client, ts, "/catalogs/providers/1/delete", url.Values{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d", resp.StatusCode)
	}
	// Provider still there.
	resp, err = client.Get(ts.URL + "/catalogs/providers")
	if err != nil {
		t.Fatalf("GET /catalogs/providers: %v", err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "Hetzner") {
		t.Fatal("in-use provider should not be deleted")
	}
}

func TestServersRequiresAuth(t *testing.T) {
	ts, _ := newTestServer(t)
	resp, err := newClient(t).Get(ts.URL + "/servers")
	if err != nil {
		t.Fatalf("GET /servers: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("expected redirect, got %d", resp.StatusCode)
	}
}

// The status dot must never render green for a server whose liveness is
// unknown. It used to fall back to the Active checkbox, so a machine that
// was offline — or simply had no Prometheus data — looked identical to one
// verified up, which is the opposite of what the indicator is for.
func TestStatusDotDoesNotFakeGreen(t *testing.T) {
	ts, database := newTestServer(t)
	client := authedClient(t, ts)
	createServer(t, client, ts, "dot-host")

	// No Prometheus configured, so Live is 0 while Active defaults to 1.
	resp, err := client.Get(ts.URL + "/servers")
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, "dot-unknown") {
		t.Error("an Active server with no liveness data should render dot-unknown")
	}
	if strings.Contains(body, `class="dot dot-ok"`) {
		t.Error("green dot rendered without verified liveness")
	}
	if !strings.Contains(body, "no liveness data") {
		t.Error("unknown dot should carry an explanatory title")
	}

	// An inactive server stays solid grey and says so — distinct from unknown.
	if _, err := database.Exec("UPDATE servers SET active = 0 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	// The list defaults to the Active tab, so ask for the inactive one.
	resp, err = client.Get(ts.URL + "/servers?status=inactive")
	if err != nil {
		t.Fatal(err)
	}
	body = readBody(t, resp)
	resp.Body.Close()
	if !strings.Contains(body, `class="dot dot-off" title="inactive"`) {
		t.Error("inactive server should render a labelled dot-off")
	}
	if strings.Contains(body, "dot-unknown") {
		t.Error("inactive server should not read as unknown")
	}
}

// All four dot states in one render, against the fake Prometheus: live-low
// and live-mid report up=1, live-high reports up=0, and not-monitored has no
// metrics at all. Guards the whole conditional, not just the branch that
// changed — the point of the fix is that "unknown" and "up" stop looking
// alike, which is only meaningful if "up" and "down" still work.
func TestStatusDotAllStates(t *testing.T) {
	ts, _ := promTestServer(t)
	client := seedLiveServers(t, ts)

	resp, err := client.Get(ts.URL + "/servers?status=all")
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, resp)
	resp.Body.Close()

	// Pair each dot with the hostname link that follows it.
	re := regexp.MustCompile(`<span class="dot (dot-[a-z]+)"[^>]*></span>\s*<a[^>]*>([^<]+)</a>`)
	got := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		got[m[2]] = m[1]
	}

	for host, want := range map[string]string{
		"live-low":      "dot-ok",
		"live-mid":      "dot-ok",
		"live-high":     "dot-err",
		"not-monitored": "dot-unknown",
	} {
		if got[host] != want {
			t.Errorf("%s: dot = %q, want %q", host, got[host], want)
		}
	}
	// The regression itself: an unmonitored host must not look like an up one.
	if got["not-monitored"] == got["live-low"] {
		t.Error("unmonitored host renders identically to a verified-up host")
	}
}
