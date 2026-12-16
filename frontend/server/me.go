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
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"portfolio-copilot/pkg/store"
)

// UserIdentity is the read-only identity returned by GET /api/me for UI
// greetings, navigation chrome, and chat turn labels.
type UserIdentity struct {
	UserID    string `json:"user_id"`
	FirstName string `json:"first_name"`
	FullName  string `json:"full_name,omitempty"`
	Email     string `json:"email,omitempty"`
	Source    string `json:"source"`
}

// HandleGetMe returns the active user's canonical user_id, display name, and IAP email.
// Resolution order for FirstName:
//  1. First name from Firestore UserProfile.FullName (skipping placeholder values)
//  2. Cleaned local-part from verified Cloud Run IAP email headers
//  3. Local fallback default profile when running without Firestore or IAP
//  4. Anonymous empty display name when no name source is available
func (s *Server) HandleGetMe(c *gin.Context) {
	caller, statusCode, err := s.resolveRequestUser(c, c.DefaultQuery("user_id", "demo_user"))
	if err != nil {
		c.JSON(statusCode, gin.H{"error": err.Error()})
		return
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, s.resolveUserIdentity(c, caller))
}

func (s *Server) resolveUserIdentity(c *gin.Context, caller CallerIdentity) UserIdentity {
	userID := caller.UserID
	iapEmail := caller.Email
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
	} else if !caller.Authenticated && iapEmail == "" && !s.RequireIAP {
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
			UserID:    userID,
			FirstName: first,
			FullName:  profileFullName,
			Email:     email,
			Source:    source,
		}
	}

	if first := extractFirstNameFromEmail(iapEmail); first != "" {
		return UserIdentity{
			UserID:    userID,
			FirstName: first,
			Email:     iapEmail,
			Source:    "iap",
		}
	}

	return UserIdentity{
		UserID:    userID,
		FirstName: "",
		Email:     email,
		Source:    "anonymous",
	}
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
