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

package config

import "testing"

func TestOIDCConfigRequiresExplicitIdentity(t *testing.T) {
	t.Setenv("IDLER_OIDC_ISSUER", "https://auth.example/")
	t.Setenv("IDLER_OIDC_CLIENT_ID", "idler")
	t.Setenv("IDLER_OIDC_CLIENT_SECRET", "secret")
	t.Setenv("IDLER_BASE_URL", "https://idler.example")
	t.Setenv("IDLER_BEHIND_TLS_PROXY", "true")
	t.Setenv("IDLER_OIDC_SUBJECTS", "")
	cfg := Load()
	if err := cfg.ValidateOIDC(); err == nil {
		t.Fatal("OIDC must not auto-link any IdP subject to the admin account")
	}
	t.Setenv("IDLER_OIDC_SUBJECTS", "fixed-subject")
	if err := Load().ValidateOIDC(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IDLER_BASE_URL", "https://idler.example/path")
	if err := Load().ValidateOIDC(); err == nil {
		t.Fatal("base URL must be an origin")
	}
	t.Setenv("IDLER_BASE_URL", "https://idler.example")
	t.Setenv("IDLER_BEHIND_TLS_PROXY", "false")
	if err := Load().ValidateOIDC(); err == nil {
		t.Fatal("SSO cookies must be Secure behind TLS proxy")
	}
	t.Setenv("IDLER_BEHIND_TLS_PROXY", "true")
	t.Setenv("IDLER_OIDC_DISCOVERY_URL", "https://other.example/.well-known/openid-configuration")
	if err := Load().ValidateOIDC(); err == nil {
		t.Fatal("discovery must stay on issuer host")
	}
}
