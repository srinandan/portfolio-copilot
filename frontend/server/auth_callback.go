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

package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	authCallbackCSRFCookie = "pc_auth_csrf"
	authCallbackCSRFTTL    = 10 * time.Minute
	authResumeCookie       = "pc_auth_resume"
	maxAuthResumeCookieLen = 3500
	authResumeTTL          = 120 * time.Second
	pendingConsentTTL      = 15 * time.Minute
	maxPendingConsents     = 1024
)

type pendingConsent struct {
	InitiatorUserID string
	SessionID       string
	UID             string
	AuthProviderID  string
	ConsentNonce    string
	ServerName      string
	Prompt          string
	ExpiresAt       time.Time
}

type authResumePayload struct {
	OwnerUserID string `json:"owner_user_id,omitempty"`
	Prompt      string `json:"prompt"`
	SessionID   string `json:"session_id,omitempty"`
	ServerName  string `json:"server_name,omitempty"`
	ExpiresAt   int64  `json:"exp"`
}

type authFinalizeRequest struct {
	SessionID             string `json:"session_id,omitempty"`
	UID                   string `json:"uid,omitempty"`
	UUID                  string `json:"uuid,omitempty"`
	AuthProviderID        string `json:"auth_provider_id,omitempty"`
	AuthProviderName      string `json:"auth_provider_name,omitempty"`
	UserIDValidationState string `json:"user_id_validation_state"`
	ConsentNonce          string `json:"consent_nonce"`
}

func pendingConsentKey(initiatorUserID, key string) string {
	return initiatorUserID + "\x00" + key
}

func (c *A2AClient) recordPendingConsent(p pendingConsent) {
	if p.ConsentNonce == "" && p.AuthProviderID == "" {
		return
	}
	initiatorUserID := strings.TrimSpace(p.InitiatorUserID)
	if initiatorUserID == "" {
		return
	}
	p.InitiatorUserID = initiatorUserID
	now := time.Now().UTC()
	if p.ExpiresAt.IsZero() {
		p.ExpiresAt = now.Add(pendingConsentTTL)
	}
	key := strings.TrimSpace(p.UID)
	if key == "" {
		key = strings.TrimSpace(p.AuthProviderID)
	}
	if key == "" {
		return
	}
	scopedKey := pendingConsentKey(initiatorUserID, key)

	c.consentMu.Lock()
	defer c.consentMu.Unlock()
	if c.pendingConsents == nil {
		c.pendingConsents = make(map[string]pendingConsent)
	}
	c.pruneExpiredConsentsLocked(now)
	if _, exists := c.pendingConsents[scopedKey]; !exists {
		for len(c.pendingConsents) >= maxPendingConsents {
			var oldestKey string
			var oldestExp time.Time
			first := true
			for k, v := range c.pendingConsents {
				if first || v.ExpiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = v.ExpiresAt
					first = false
				}
			}
			if first {
				break
			}
			delete(c.pendingConsents, oldestKey)
		}
	}
	c.pendingConsents[scopedKey] = p
}

func (c *A2AClient) findPendingConsentLocked(initiatorUserID, uid, authProvider string) (string, pendingConsent, bool) {
	if uid != "" {
		scoped := pendingConsentKey(initiatorUserID, uid)
		if p, ok := c.pendingConsents[scoped]; ok && p.InitiatorUserID == initiatorUserID {
			return scoped, p, true
		}
	}
	if authProvider != "" {
		scoped := pendingConsentKey(initiatorUserID, authProvider)
		if p, ok := c.pendingConsents[scoped]; ok && p.InitiatorUserID == initiatorUserID {
			return scoped, p, true
		}
		prefix := initiatorUserID + "\x00"
		for k, p := range c.pendingConsents {
			if strings.HasPrefix(k, prefix) && p.InitiatorUserID == initiatorUserID && authProviderMatches(authProvider, p.AuthProviderID) {
				return k, p, true
			}
		}
	}
	return "", pendingConsent{}, false
}

func (c *A2AClient) lookupPendingConsent(initiatorUserID, uid, authProvider string) (string, pendingConsent, bool) {
	now := time.Now().UTC()
	initiatorUserID = strings.TrimSpace(initiatorUserID)
	uid = strings.TrimSpace(uid)
	authProvider = strings.TrimSpace(authProvider)
	if initiatorUserID == "" {
		return "", pendingConsent{}, false
	}

	c.consentMu.Lock()
	defer c.consentMu.Unlock()
	c.pruneExpiredConsentsLocked(now)
	return c.findPendingConsentLocked(initiatorUserID, uid, authProvider)
}

func (c *A2AClient) takePendingConsent(initiatorUserID, uid, authProvider string) (pendingConsent, bool) {
	now := time.Now().UTC()
	initiatorUserID = strings.TrimSpace(initiatorUserID)
	uid = strings.TrimSpace(uid)
	authProvider = strings.TrimSpace(authProvider)
	if initiatorUserID == "" {
		return pendingConsent{}, false
	}

	c.consentMu.Lock()
	defer c.consentMu.Unlock()
	c.pruneExpiredConsentsLocked(now)
	key, p, ok := c.findPendingConsentLocked(initiatorUserID, uid, authProvider)
	if !ok {
		return pendingConsent{}, false
	}
	delete(c.pendingConsents, key)
	return p, true
}

func (c *A2AClient) pruneExpiredConsentsLocked(now time.Time) {
	for k, v := range c.pendingConsents {
		if !v.ExpiresAt.IsZero() && now.After(v.ExpiresAt) {
			delete(c.pendingConsents, k)
		}
	}
}

func authProviderMatches(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	return a == b || path.Base(a) == path.Base(b)
}

func (c *A2AClient) finalizeConsent(ctx context.Context, req authFinalizeRequest) error {
	buf, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal auth finalize request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/auth/finalize", bytes.NewReader(buf))
	if err != nil {
		return fmt.Errorf("build auth finalize HTTP request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	if c.authMode != "none" && c.tokenFn != nil {
		tok, err := c.tokenFn(ctx, c.targetAudience())
		if err != nil {
			return fmt.Errorf("mint caller token: %w", err)
		}
		httpReq.Header.Set("Authorization", "Bearer "+tok)
	}

	httpClient := c.httpClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("call agent /v1/auth/finalize: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("agent /v1/auth/finalize returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func generateAuthCSRFToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// authCSRFCookieSpec uses the __Host- prefix on HTTPS (requiring Secure=true,
// Path="/", and no Domain per RFC 6265bis) to prevent sibling-subdomain cookie
// tossing, while staying usable on plain HTTP localhost in development.
func authCSRFCookieSpec(r *http.Request) (name, cookiePath string, secure bool) {
	if isHTTPS(r) {
		return "__Host-" + authCallbackCSRFCookie, "/", true
	}
	return authCallbackCSRFCookie, "/auth/callback", false
}

func (s *Server) authCSRFSigningKey() []byte {
	base := getFallbackAuthResumeKey()
	if s != nil && len(s.ReviewerScopeKey) > 0 {
		base = s.ReviewerScopeKey
	}
	mac := hmac.New(sha256.New, base)
	mac.Write([]byte("pc_auth_csrf_v1"))
	return mac.Sum(nil)
}

func signAuthCSRFToken(key []byte, userID, nonce string, expiresAt time.Time) string {
	expStr := strconv.FormatInt(expiresAt.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(userID))
	mac.Write([]byte{0})
	mac.Write([]byte(nonce))
	mac.Write([]byte{0})
	mac.Write([]byte(expStr))
	return nonce + "." + expStr + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func verifyAuthCSRFToken(key []byte, userID, token string, now time.Time) bool {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return false
	}
	expUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || now.UTC().Unix() > expUnix {
		return false
	}
	gotMAC, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(userID))
	mac.Write([]byte{0})
	mac.Write([]byte(parts[0]))
	mac.Write([]byte{0})
	mac.Write([]byte(parts[1]))
	return hmac.Equal(gotMAC, mac.Sum(nil))
}

type authCallbackConfirmData struct {
	TargetLabel           string
	CSRFToken             string
	UUID                  string
	AuthProviderName      string
	UserIDValidationState string
}

var authCallbackConfirmTmpl = template.Must(template.New("auth_confirm").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Confirm Authorization — Portfolio Copilot</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #0f172a; color: #f8fafc; display: flex; align-items: center; justify-content: center; min-height: 100vh; margin: 0; padding: 1rem; }
    .card { background: #1e293b; border: 1px solid #334155; border-radius: 12px; max-width: 440px; width: 100%; padding: 2rem; box-shadow: 0 20px 40px rgba(0,0,0,0.4); }
    h1 { font-size: 1.25rem; margin: 0 0 0.75rem; }
    p { color: #cbd5e1; line-height: 1.5; margin: 0 0 1.5rem; }
    button { background: #2563eb; color: #ffffff; border: 0; border-radius: 8px; padding: 0.75rem 1.25rem; font-size: 0.95rem; font-weight: 600; cursor: pointer; width: 100%; }
    button:hover { background: #1d4ed8; }
  </style>
</head>
<body>
  <div class="card">
    <h1>Complete authorization</h1>
    <p>Confirm saving your Google OAuth consent for <strong>{{.TargetLabel}}</strong> in Portfolio Copilot.</p>
    <form method="POST" action="/auth/callback">
      <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
      <input type="hidden" name="uuid" value="{{.UUID}}">
      <input type="hidden" name="auth_provider_name" value="{{.AuthProviderName}}">
      <input type="hidden" name="user_id_validation_state" value="{{.UserIDValidationState}}">
      <button type="submit">Complete Authorization</button>
    </form>
  </div>
</body>
</html>`))

var authCallbackErrorTmpl = template.Must(template.New("auth_error").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Authorization Failed — Portfolio Copilot</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #0f172a; color: #f8fafc; display: flex; align-items: center; justify-content: center; min-height: 100vh; margin: 0; padding: 1rem; }
    .card { background: #1e293b; border: 1px solid #334155; border-radius: 12px; max-width: 440px; width: 100%; padding: 2rem; box-shadow: 0 20px 40px rgba(0,0,0,0.4); }
    h1 { font-size: 1.25rem; margin: 0 0 0.75rem; color: #f87171; }
    p { color: #cbd5e1; line-height: 1.5; margin: 0 0 1.5rem; }
    a { display: inline-block; background: #334155; color: #ffffff; text-decoration: none; border-radius: 8px; padding: 0.75rem 1.25rem; font-size: 0.95rem; font-weight: 600; text-align: center; width: 100%; box-sizing: border-box; }
    a:hover { background: #475569; }
  </style>
</head>
<body>
  <div class="card">
    <h1>Authorization could not be completed</h1>
    <p>{{.}}</p>
    <a href="/">Return to Portfolio Copilot</a>
  </div>
</body>
</html>`))

func writeAuthCallbackHTML(ctx *gin.Context, status int, html string) {
	ctx.Header("Content-Type", "text/html; charset=utf-8")
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	ctx.String(status, html)
}

func renderAuthCallbackError(ctx *gin.Context, status int, message string) {
	var buf bytes.Buffer
	_ = authCallbackErrorTmpl.Execute(&buf, message)
	writeAuthCallbackHTML(ctx, status, buf.String())
}

// HandleAuthCallbackGet validates an Agent Identity Auth Manager 3LO redirect
// without mutating state and renders a CSRF-protected confirmation page.
func (s *Server) HandleAuthCallbackGet(ctx *gin.Context) {
	if s.Agent == nil {
		renderAuthCallbackError(ctx, http.StatusServiceUnavailable, "Agent backend is not configured.")
		return
	}
	caller, statusCode, err := s.resolveRequestUser(ctx, "")
	if err != nil {
		renderAuthCallbackError(ctx, statusCode, "Authentication is required to complete authorization.")
		return
	}

	q := ctx.Request.URL.Query()
	validationState := firstNonEmpty(q.Get("user_id_validation_state"), q.Get("userIdValidationState"))
	authProvider := firstNonEmpty(q.Get("auth_provider_name"), q.Get("auth_provider_id"), q.Get("authProviderId"))
	uid := firstNonEmpty(q.Get("uuid"), q.Get("uid"))

	if validationState == "" {
		renderAuthCallbackError(ctx, http.StatusBadRequest, "Missing validation state from the OAuth provider. Please return to Portfolio Copilot and start authorization again.")
		return
	}

	_, pending, ok := s.Agent.lookupPendingConsent(caller.UserID, uid, authProvider)
	if !ok {
		renderAuthCallbackError(ctx, http.StatusBadRequest, "No pending authorization request was found or it expired. Please return to Portfolio Copilot and ask again to start a fresh sign-in.")
		return
	}

	csrfNonce, err := generateAuthCSRFToken()
	if err != nil {
		renderAuthCallbackError(ctx, http.StatusInternalServerError, "Failed to initialize confirmation token. Please try again.")
		return
	}
	csrfToken := signAuthCSRFToken(s.authCSRFSigningKey(), caller.UserID, csrfNonce, time.Now().UTC().Add(authCallbackCSRFTTL))
	csrfCookieName, csrfCookiePath, csrfSecure := authCSRFCookieSpec(ctx.Request)

	//nolint:gosec // G124: Secure is derived dynamically via isHTTPS so Cloud Run enforces Secure=true while localhost HTTP dev remains usable.
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name:     csrfCookieName,
		Value:    csrfToken,
		Path:     csrfCookiePath,
		MaxAge:   int(authCallbackCSRFTTL.Seconds()),
		HttpOnly: true,
		Secure:   csrfSecure,
		SameSite: http.SameSiteLaxMode,
	})

	targetLabel := firstNonEmpty(pending.ServerName, path.Base(pending.AuthProviderID), path.Base(authProvider), "this service")
	var buf bytes.Buffer
	if err := authCallbackConfirmTmpl.Execute(&buf, authCallbackConfirmData{
		TargetLabel:           targetLabel,
		CSRFToken:             csrfToken,
		UUID:                  pending.UID,
		AuthProviderName:      pending.AuthProviderID,
		UserIDValidationState: validationState,
	}); err != nil {
		renderAuthCallbackError(ctx, http.StatusInternalServerError, "Failed to render confirmation page.")
		return
	}
	writeAuthCallbackHTML(ctx, http.StatusOK, buf.String())
}

// HandleAuthCallbackPost completes the 3LO handshake by calling POST /v1/auth/finalize
// on portfolio-copilot-agent under the BFF's IAP service account identity.
func (s *Server) HandleAuthCallbackPost(ctx *gin.Context) {
	if s.Agent == nil {
		renderAuthCallbackError(ctx, http.StatusServiceUnavailable, "Agent backend is not configured.")
		return
	}
	caller, statusCode, err := s.resolveRequestUser(ctx, "")
	if err != nil {
		renderAuthCallbackError(ctx, statusCode, "Authentication is required to complete authorization.")
		return
	}

	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 1<<20)
	if err := ctx.Request.ParseForm(); err != nil {
		renderAuthCallbackError(ctx, http.StatusBadRequest, "Invalid confirmation submission.")
		return
	}

	csrfCookieName, csrfCookiePath, csrfSecure := authCSRFCookieSpec(ctx.Request)
	csrfCookie, err := ctx.Request.Cookie(csrfCookieName)
	formCSRF := strings.TrimSpace(ctx.Request.PostFormValue("csrf_token"))
	if err != nil || csrfCookie.Value == "" || formCSRF == "" ||
		subtle.ConstantTimeCompare([]byte(csrfCookie.Value), []byte(formCSRF)) != 1 ||
		!verifyAuthCSRFToken(s.authCSRFSigningKey(), caller.UserID, formCSRF, time.Now().UTC()) {
		renderAuthCallbackError(ctx, http.StatusForbidden, "Invalid or expired confirmation token. Please return to Portfolio Copilot and start authorization again.")
		return
	}

	//nolint:gosec // G124: Secure is derived dynamically via isHTTPS so Cloud Run enforces Secure=true while localhost HTTP dev remains usable.
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name:     csrfCookieName,
		Value:    "",
		Path:     csrfCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   csrfSecure,
		SameSite: http.SameSiteLaxMode,
	})

	validationState := strings.TrimSpace(ctx.Request.PostFormValue("user_id_validation_state"))
	authProvider := strings.TrimSpace(ctx.Request.PostFormValue("auth_provider_name"))
	uid := strings.TrimSpace(ctx.Request.PostFormValue("uuid"))
	if validationState == "" {
		renderAuthCallbackError(ctx, http.StatusBadRequest, "Missing validation state. Please return to Portfolio Copilot and start authorization again.")
		return
	}

	pending, ok := s.Agent.takePendingConsent(caller.UserID, uid, authProvider)
	if !ok {
		renderAuthCallbackError(ctx, http.StatusBadRequest, "Pending authorization request was not found or expired. Please return to Portfolio Copilot and ask again.")
		return
	}

	err = s.Agent.finalizeConsent(ctx.Request.Context(), authFinalizeRequest{
		SessionID:             pending.SessionID,
		UID:                   pending.UID,
		UUID:                  pending.UID,
		AuthProviderID:        pending.AuthProviderID,
		AuthProviderName:      pending.AuthProviderID,
		UserIDValidationState: validationState,
		ConsentNonce:          pending.ConsentNonce,
	})
	if err != nil {
		slog.ErrorContext(ctx.Request.Context(), "3LO consent finalization failed", "error", err)
		renderAuthCallbackError(ctx, http.StatusBadGateway, "Could not finalize credentials with the agent backend. Please return to Portfolio Copilot and retry.")
		return
	}

	s.setAuthResumeCookie(ctx, pending)
	redirectTarget := "/?auth_finalized=1"
	if pending.ServerName != "" {
		redirectTarget += "&server=" + url.QueryEscape(pending.ServerName)
	}
	ctx.Header("Cache-Control", "no-store")
	ctx.Redirect(http.StatusSeeOther, redirectTarget)
}

var (
	fallbackAuthResumeKeyOnce sync.Once
	fallbackAuthResumeKey     []byte
)

func getFallbackAuthResumeKey() []byte {
	fallbackAuthResumeKeyOnce.Do(func() {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic("crypto/rand failed generating auth resume signing key: " + err.Error())
		}
		fallbackAuthResumeKey = key
	})
	return fallbackAuthResumeKey
}

func (s *Server) authResumeSigningKey() []byte {
	if s != nil && len(s.ReviewerScopeKey) > 0 {
		mac := hmac.New(sha256.New, s.ReviewerScopeKey)
		mac.Write([]byte("pc_auth_resume_v1"))
		return mac.Sum(nil)
	}
	return getFallbackAuthResumeKey()
}

func signAuthResumeValue(key, rawPayload []byte) string {
	encodedPayload := base64.RawURLEncoding.EncodeToString(rawPayload)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(encodedPayload))
	encodedMAC := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encodedPayload + "." + encodedMAC
}

func verifyAuthResumeValue(key []byte, cookieVal string) ([]byte, bool) {
	encodedPayload, encodedMAC, ok := strings.Cut(strings.TrimSpace(cookieVal), ".")
	if !ok || encodedPayload == "" || encodedMAC == "" || strings.Contains(encodedMAC, ".") {
		return nil, false
	}
	gotMAC, err := base64.RawURLEncoding.DecodeString(encodedMAC)
	if err != nil {
		return nil, false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(encodedPayload))
	if !hmac.Equal(gotMAC, mac.Sum(nil)) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(encodedPayload)
	if err != nil {
		return nil, false
	}
	return raw, true
}

func (s *Server) setAuthResumeCookie(ctx *gin.Context, pending pendingConsent) {
	prompt := strings.TrimSpace(pending.Prompt)
	ownerUserID := strings.TrimSpace(pending.InitiatorUserID)
	if prompt == "" || ownerUserID == "" {
		return
	}
	raw, err := json.Marshal(authResumePayload{
		OwnerUserID: ownerUserID,
		Prompt:      prompt,
		SessionID:   pending.SessionID,
		ServerName:  pending.ServerName,
		ExpiresAt:   time.Now().UTC().Add(authResumeTTL).Unix(),
	})
	if err != nil {
		return
	}
	signed := signAuthResumeValue(s.authResumeSigningKey(), raw)
	if len(signed) > maxAuthResumeCookieLen {
		return
	}
	//nolint:gosec // G124: Secure is derived dynamically via isHTTPS so Cloud Run enforces Secure=true while localhost HTTP dev remains usable.
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name:     authResumeCookie,
		Value:    signed,
		Path:     "/api/auth/resume",
		MaxAge:   120,
		HttpOnly: true,
		Secure:   isHTTPS(ctx.Request),
		SameSite: http.SameSiteLaxMode,
	})
}

// HandleAuthResume returns and clears the short-lived HttpOnly cookie carrying
// the pending prompt and session ID from a completed 3LO OAuth callback. This
// preserves user context even when the OAuth continue URI lands on a different
// Cloud Run hostname alias than the one where the turn started.
func (s *Server) HandleAuthResume(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	caller, statusCode, err := s.resolveRequestUser(ctx, "")
	if err != nil {
		ctx.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}
	c, err := ctx.Request.Cookie(authResumeCookie)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		ctx.Status(http.StatusNoContent)
		return
	}
	//nolint:gosec // G124: Secure is derived dynamically via isHTTPS so Cloud Run enforces Secure=true while localhost HTTP dev remains usable.
	http.SetCookie(ctx.Writer, &http.Cookie{
		Name:     authResumeCookie,
		Value:    "",
		Path:     "/api/auth/resume",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPS(ctx.Request),
		SameSite: http.SameSiteLaxMode,
	})
	raw, ok := verifyAuthResumeValue(s.authResumeSigningKey(), c.Value)
	if !ok {
		ctx.Status(http.StatusNoContent)
		return
	}
	var payload authResumePayload
	if err := json.Unmarshal(raw, &payload); err != nil || strings.TrimSpace(payload.Prompt) == "" {
		ctx.Status(http.StatusNoContent)
		return
	}
	if payload.OwnerUserID == "" || payload.OwnerUserID != caller.UserID {
		ctx.Status(http.StatusNoContent)
		return
	}
	if payload.ExpiresAt <= 0 || time.Now().UTC().Unix() > payload.ExpiresAt {
		ctx.Status(http.StatusNoContent)
		return
	}
	payload.OwnerUserID = ""
	ctx.JSON(http.StatusOK, payload)
}
