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
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// A rendered numeric input has to satisfy its own constraint attributes, or the
// browser cancels the submit before there is any HTTP request: the save appears
// to do nothing, no server log line exists, and no server-side validation
// message can be shown because nothing was ever sent. Two real cases reached
// here — the settings pop-up rendered pm_sync_interval_minutes="0" against
// min="15" (see settings.go), and a price stored with more precision than the
// form's step renders off-step.

var numberInputRE = regexp.MustCompile(`<input[^>]*type="number"[^>]*>`)

func htmlAttr(tag, name string) string {
	m := regexp.MustCompile(`\b` + name + `="([^"]*)"`).FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return m[1]
}

// assertNumberInputsSubmittable checks every numeric input in a rendered page
// and returns the field names it saw, so callers can also require that the
// fields they care about are present at all.
func assertNumberInputsSubmittable(t *testing.T, page, body string) map[string]bool {
	t.Helper()
	seen := map[string]bool{}
	for _, tag := range numberInputRE.FindAllString(body, -1) {
		name := htmlAttr(tag, "name")
		if name == "" {
			name = "<unnamed>"
		}
		seen[name] = true
		raw := htmlAttr(tag, "value")
		if raw == "" {
			continue
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			t.Errorf("%s: %s renders value %q, which is not a number", page, name, raw)
			continue
		}
		min, hasMin := parseNumAttr(tag, name, page, "min", t)
		max, hasMax := parseNumAttr(tag, name, page, "max", t)
		if hasMin && value < min {
			t.Errorf("%s: %s renders %s below its own min=%s, so no save can be submitted", page, name, raw, htmlAttr(tag, "min"))
		}
		if hasMax && value > max {
			t.Errorf("%s: %s renders %s above its own max=%s, so no save can be submitted", page, name, raw, htmlAttr(tag, "max"))
		}
		// HTML measures the step from min when there is one, else from zero,
		// and defaults the step to 1. step="any" is the opt-out.
		stepAttr := htmlAttr(tag, "step")
		if stepAttr == "" {
			stepAttr = "1"
		}
		step, err := strconv.ParseFloat(stepAttr, 64)
		if err != nil || step <= 0 {
			continue
		}
		base := 0.0
		if hasMin {
			base = min
		}
		ratio := (value - base) / step
		if math.Abs(ratio-math.Round(ratio)) > 1e-6 {
			t.Errorf("%s: %s renders %s which is not a whole %s-step from %s, so no save can be submitted",
				page, name, raw, stepAttr, strconv.FormatFloat(base, 'g', -1, 64))
		}
	}
	return seen
}

func parseNumAttr(tag, name, page, attr string, t *testing.T) (float64, bool) {
	t.Helper()
	raw := htmlAttr(tag, attr)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Errorf("%s: %s declares %s=%q, which is not a number", page, name, attr, raw)
		return 0, false
	}
	return v, true
}

// TestServerFormRendersStoredPricesAsSubmittable covers the fields a price with
// sub-cent precision can land in: both are written by the API and the importer,
// not only by the form.
func TestServerFormRendersStoredPricesAsSubmittable(t *testing.T) {
	ts, db, _ := newTestServerFull(t)
	defer ts.Close()
	client := authedClient(t, ts)
	createServer(t, client, ts, "precise-price")
	if _, err := db.Exec("UPDATE pricings SET price = 4.999 WHERE service_id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE servers SET initial_price = 1.2345 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	resp, err := client.Get(ts.URL + "/servers/1/edit")
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if !strings.Contains(body, `value="4.999"`) {
		t.Fatal("edit form did not pre-fill the stored price, so this proves nothing")
	}
	seen := assertNumberInputsSubmittable(t, "server edit", body)
	for _, name := range []string{"price", "initial_price"} {
		if !seen[name] {
			t.Errorf("server edit form has no %s input", name)
		}
	}
}

// TestSettingsFormSurvivesAnUnreadableRow covers the other route to the same
// lockout: memoSettings hands the form its fallback row when settings cannot be
// read, and that row has to carry the schema defaults rather than Go zeros.
func TestSettingsFormSurvivesAnUnreadableRow(t *testing.T) {
	ts, db, _ := newTestServerFull(t)
	defer ts.Close()
	client := authedClient(t, ts)
	if _, err := db.Exec("DELETE FROM settings WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	resp := hxDo(t, client, ts, http.MethodGet, "/settings", "", nil)
	body := readBody(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings panel with an unreadable row: status %d", resp.StatusCode)
	}
	fallback := ""
	for _, tag := range numberInputRE.FindAllString(body, -1) {
		if htmlAttr(tag, "name") == "pm_sync_interval_minutes" {
			fallback = htmlAttr(tag, "value")
		}
	}
	if fallback != "360" {
		t.Fatalf("pm_sync_interval_minutes fell back to %q, want the schema default 360", fallback)
	}
	assertNumberInputsSubmittable(t, "settings", body)
}
