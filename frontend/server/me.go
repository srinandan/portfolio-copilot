package main

import (
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/store"
)

// UserIdentity is the read-only display identity returned by GET /api/me for
// UI greetings, navigation chrome, and chat turn labels. It is never used for
// authorization decisions.
type UserIdentity struct {
	FirstName string `json:"first_name"`
	FullName  string `json:"full_name,omitempty"`
	Email     string `json:"email,omitempty"`
	Source    string `json:"source"`
}

// HandleGetMe returns the active user's display name and IAP email.
// Resolution order:
//  1. First name from Firestore UserProfile.FullName (skipping placeholder values)
//  2. Cleaned local-part from verified Cloud Run IAP email headers
//  3. Local fallback default profile when running without Firestore or IAP
//  4. Anonymous empty identity when no name source is available
func (s *Server) HandleGetMe(c *gin.Context) {
	userID, err := validateUserID(c.DefaultQuery("user_id", "demo_user"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user_id parameter"})
		return
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, s.resolveUserIdentity(c, userID))
}

func (s *Server) resolveUserIdentity(c *gin.Context, userID string) UserIdentity {
	iapEmail := extractIAPEmail(c)
	var profileFullName, profileEmail string

	if s.Store != nil {
		profile, err := s.Store.GetUserProfile(c.Request.Context(), userID)
		if err != nil && !store.IsNotFound(err) {
			slog.WarnContext(c.Request.Context(), "Failed to read user profile for /api/me; falling back to IAP identity",
				"user_id", userID, "error", err)
		} else if profile != nil {
			profileFullName = strings.TrimSpace(profile.FullName)
			profileEmail = strings.TrimSpace(profile.Email)
		}
	} else if iapEmail == "" {
		def := defaultUserProfile()
		profileFullName = strings.TrimSpace(def.FullName)
		profileEmail = strings.TrimSpace(def.Email)
	}

	email := iapEmail
	if email == "" {
		email = profileEmail
	}

	if first := extractFirstNameFromFullName(profileFullName); first != "" {
		source := "profile"
		if s.Store == nil {
			source = "default"
		}
		return UserIdentity{
			FirstName: first,
			FullName:  profileFullName,
			Email:     email,
			Source:    source,
		}
	}

	if first := extractFirstNameFromEmail(iapEmail); first != "" {
		return UserIdentity{
			FirstName: first,
			Email:     iapEmail,
			Source:    "iap",
		}
	}

	return UserIdentity{
		FirstName: "",
		Email:     email,
		Source:    "anonymous",
	}
}

// extractIAPEmail extracts the authenticated caller email forwarded by Cloud Run
// Native IAP via X-Goog-Authenticated-User-Email or the X-Goog-IAP-JWT-Assertion
// payload. IAP validates the JWT at ingress before forwarding these headers.
func extractIAPEmail(c *gin.Context) string {
	if raw := strings.TrimSpace(c.GetHeader("X-Goog-Authenticated-User-Email")); raw != "" {
		if idx := strings.Index(raw, ":"); idx >= 0 {
			raw = raw[idx+1:]
		}
		return strings.TrimSpace(raw)
	}

	jwtAssertion := strings.TrimSpace(c.GetHeader("X-Goog-IAP-JWT-Assertion"))
	if jwtAssertion == "" {
		return ""
	}
	parts := strings.Split(jwtAssertion, ".")
	if len(parts) != 3 {
		return ""
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return ""
	}
	return strings.TrimSpace(claims.Email)
}

func extractFirstNameFromFullName(fullName string) string {
	trimmed := strings.TrimSpace(fullName)
	if trimmed == "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "demo_user", "demo user", "user", "unknown":
		return ""
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func extractFirstNameFromEmail(email string) string {
	trimmed := strings.TrimSpace(email)
	if trimmed == "" {
		return ""
	}
	local := trimmed
	if at := strings.Index(trimmed, "@"); at >= 0 {
		local = trimmed[:at]
	}
	tokens := strings.FieldsFunc(local, func(r rune) bool {
		return r == '.' || r == '_' || r == '-' || r == '+'
	})
	if len(tokens) == 0 {
		return ""
	}
	first := tokens[0]
	runes := []rune(first)
	if len(runes) == 0 {
		return ""
	}
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}
