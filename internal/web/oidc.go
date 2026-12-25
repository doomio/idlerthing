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
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const oidcCookieAge = 5 * time.Minute

type oidcLogin struct {
	subjects map[string]struct{}
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
	verify   func(*http.Request, string, string) (string, error)
}

// newOIDCLogin resolves the IdP and freezes the pinned subject allowlist into a
// provider that can be published atomically. Discovery failures are returned to
// the caller, which decides whether they are fatal (see StartOIDC).
func (s *Server) newOIDCLogin(ctx context.Context, issuer, discoveryURL, clientID, clientSecret, baseURL, subjects string) (*oidcLogin, error) {
	allowed := make(map[string]struct{})
	for _, id := range strings.Split(subjects, ",") {
		if id == "" || strings.TrimSpace(id) != id {
			return nil, errors.New("OIDC subjects must be nonempty and exact")
		}
		allowed[id] = struct{}{}
	}
	var provider *oidc.Provider
	var err error
	if discoveryURL != "" {
		provider, err = oidcProvider(ctx, discoveryURL, issuer)
	} else {
		provider, err = oidc.NewProvider(ctx, issuer)
	}
	if err != nil {
		return nil, err
	}
	return &oidcLogin{
		subjects: allowed,
		oauth:    oauth2.Config{ClientID: clientID, ClientSecret: clientSecret, RedirectURL: strings.TrimRight(baseURL, "/") + "/auth/oidc/callback", Endpoint: provider.Endpoint(), Scopes: []string{oidc.ScopeOpenID}},
		verifier: provider.Verifier(&oidc.Config{ClientID: clientID}),
	}, nil
}

// currentOIDC returns the enabled provider, or nil while SSO is unavailable.
// Handlers take this snapshot once so a concurrent retry cannot swap the config
// and the subject allowlist underneath a single request.
func (s *Server) currentOIDC() *oidcLogin {
	s.oidcMu.RLock()
	defer s.oidcMu.RUnlock()
	return s.oidc
}

func (s *Server) publishOIDC(o *oidcLogin) {
	s.oidcMu.Lock()
	defer s.oidcMu.Unlock()
	s.oidc = o
}

// StartOIDC enables explicitly pinned IdP identities for this single-admin app
// without holding the process hostage to its IdP. When discovery fails because
// the request never completed — the 2026-12-25 cutover, where DNS inside the
// freshly recreated tunnel was not answering yet — the app starts anyway and a
// background retry publishes the provider once the IdP answers. Until then the
// login page has no SSO button, and password login, the documented recovery
// path, works.
//
// Everything the IdP actually answered about stays fatal: a mismatched issuer, a
// non-HTTPS endpoint or an unreadable document is a configuration error, and
// retrying one only delays saying so.
func (s *Server) StartOIDC(ctx context.Context, issuer, discoveryURL, clientID, clientSecret, baseURL, subjects string) error {
	attempt := func(ctx context.Context) (*oidcLogin, error) {
		return s.newOIDCLogin(ctx, issuer, discoveryURL, clientID, clientSecret, baseURL, subjects)
	}
	o, err := s.discoverOIDC(ctx, attempt)
	if err == nil {
		s.publishOIDC(o)
		return nil
	}
	if !oidcUnreachable(err) {
		return err
	}
	slog.Warn("OIDC discovery unreachable, starting without SSO and retrying in the background", "err", err)
	go s.retryOIDC(ctx, attempt, time.After)
	return nil
}

// oidcRetryWaits is the capped backoff between background discovery attempts:
// quick enough to ride out a tunnel's DNS warm-up, slow enough that a dead
// resolver is not hammered for hours.
var oidcRetryWaits = []time.Duration{5 * time.Second, 15 * time.Second, time.Minute, 5 * time.Minute}

// oidcAttemptTimeout bounds one discovery attempt. A dead resolver answers at
// once, but a path that drops packets can hold a dial open indefinitely.
const oidcAttemptTimeout = 10 * time.Second

// discoverOIDC runs a single attempt under the per-attempt deadline, so one
// silent network path cannot consume the whole startup.
func (s *Server) discoverOIDC(parent context.Context, attempt func(context.Context) (*oidcLogin, error)) (*oidcLogin, error) {
	ctx, cancel := context.WithTimeout(parent, oidcAttemptTimeout)
	defer cancel()
	return attempt(ctx)
}

// retryOIDC publishes the provider the first time an attempt succeeds, then
// stops; a permanently broken configuration degrades to "no SSO" rather than
// looping forever. after is injected so tests can drive the schedule.
func (s *Server) retryOIDC(parent context.Context, attempt func(context.Context) (*oidcLogin, error), after func(time.Duration) <-chan time.Time) {
	for round := 1; ; round++ {
		wait := oidcRetryWaits[min(round, len(oidcRetryWaits))-1]
		select {
		case <-parent.Done():
			return
		case <-after(wait):
		}
		o, err := s.discoverOIDC(parent, attempt)
		if err == nil {
			s.publishOIDC(o)
			slog.Info("OIDC discovery recovered, SSO login enabled", "attempts", round)
			return
		}
		if !oidcUnreachable(err) {
			slog.Error("OIDC discovery rejected the configuration, leaving SSO disabled", "err", err)
			return
		}
		if round < 5 || round%20 == 0 {
			slog.Warn("OIDC discovery still unreachable", "attempts", round, "err", err)
		}
	}
}

// oidcUnreachable reports whether err means "the discovery document never
// arrived". net/http returns every request-level failure — DNS, refused
// connect, dial timeout, TLS handshake — as *url.Error, and go-oidc hands that
// error back unwrapped from NewProvider.
func oidcUnreachable(err error) bool {
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

func oidcProvider(ctx context.Context, discoveryURL, issuer string) (*oidc.Provider, error) {
	u, err := url.Parse(discoveryURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("OIDC discovery URL must be HTTPS")
	}
	client := http.DefaultClient
	if configured, ok := ctx.Value(oauth2.HTTPClient).(*http.Client); ok {
		client = configured
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OIDC discovery returned HTTP %d", resp.StatusCode)
	}
	var cfg oidc.ProviderConfig
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&cfg); err != nil {
		return nil, err
	}
	if cfg.IssuerURL != issuer {
		return nil, errors.New("OIDC discovery issuer mismatch")
	}
	for _, endpoint := range []string{cfg.IssuerURL, cfg.AuthURL, cfg.TokenURL, cfg.JWKSURL} {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
			return nil, errors.New("OIDC endpoint must be HTTPS")
		}
	}
	return cfg.NewProvider(ctx), nil
}

func (s *Server) oidcCookie(w http.ResponseWriter, r *http.Request, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/auth/oidc/", MaxAge: age, Expires: time.Now().Add(time.Duration(age) * time.Second), HttpOnly: true, Secure: s.cookieSecure(r), SameSite: http.SameSiteLaxMode})
}

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	o := s.currentOIDC()
	if o == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	state, err := randomToken(32)
	if err != nil {
		http.Error(w, errMsgServerErr, 500)
		return
	}
	nonce, err := randomToken(32)
	if err != nil {
		http.Error(w, errMsgServerErr, 500)
		return
	}
	s.oidcCookie(w, r, "idler_oidc_state", state, int(oidcCookieAge.Seconds()))
	s.oidcCookie(w, r, "idler_oidc_nonce", nonce, int(oidcCookieAge.Seconds()))
	verifier := oauth2.GenerateVerifier()
	s.oidcCookie(w, r, "idler_oidc_pkce", verifier, int(oidcCookieAge.Seconds()))
	http.Redirect(w, r, o.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	o := s.currentOIDC()
	if o == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	state, e1 := r.Cookie("idler_oidc_state")
	nonce, e2 := r.Cookie("idler_oidc_nonce")
	pkce, e3 := r.Cookie("idler_oidc_pkce")
	s.oidcCookie(w, r, "idler_oidc_state", "", -1)
	s.oidcCookie(w, r, "idler_oidc_nonce", "", -1)
	s.oidcCookie(w, r, "idler_oidc_pkce", "", -1)
	if e1 != nil || e2 != nil || e3 != nil || state.Value == "" || nonce.Value == "" || pkce.Value == "" || subtle.ConstantTimeCompare([]byte(state.Value), []byte(r.URL.Query().Get("state"))) != 1 || r.URL.Query().Get("code") == "" {
		http.Error(w, "invalid OIDC callback", http.StatusForbidden)
		return
	}
	var subject string
	var err error
	if o.verify != nil {
		subject, err = o.verify(r, r.URL.Query().Get("code"), nonce.Value)
	} else {
		subject, err = o.verifyCode(r.Context(), r.URL.Query().Get("code"), nonce.Value, pkce.Value)
	}
	_, authorized := o.subjects[subject]
	if err != nil || subject == "" || !authorized {
		slog.Warn("OIDC login rejected", "reason", "identity not authorized or token verification failed")
		http.Error(w, "OIDC identity not authorized", http.StatusForbidden)
		return
	}
	var id int
	var hash string
	if err := s.db.QueryRowContext(r.Context(), "SELECT id,password_hash FROM users LIMIT 1").Scan(&id, &hash); err != nil {
		http.Error(w, errMsgServerErr, 500)
		return
	}
	if err := s.createSession(w, r, id, hash); err != nil {
		http.Error(w, errMsgServerErr, 500)
		return
	}
	slog.Info("OIDC login authenticated", "from", s.clientIP(r))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (o *oidcLogin) verifyCode(ctx context.Context, code, nonce, pkce string) (string, error) {
	tok, err := o.oauth.Exchange(ctx, code, oauth2.VerifierOption(pkce))
	if err != nil {
		return "", err
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		return "", errors.New("missing ID token")
	}
	id, err := o.verifier.Verify(ctx, raw)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(nonce)) != 1 {
		return "", errors.New("OIDC nonce mismatch")
	}
	return id.Subject, nil
}
