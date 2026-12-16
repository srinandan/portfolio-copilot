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
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestStructuredLogMiddleware_ExtractsTraceID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	InitLogger()

	r := gin.New()
	r.Use(StructuredLogMiddleware())

	var extractedTraceID string

	r.GET("/test", func(c *gin.Context) {
		extractedTraceID = GetTraceID(c.Request.Context())
		c.String(http.StatusOK, "ok")
	})

	req, _ := http.NewRequest("GET", "/test", nil)
	req.Header.Set("X-Cloud-Trace-Context", "test-trace-id-123")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "test-trace-id-123", extractedTraceID)
}

func TestGetTraceID_Empty(t *testing.T) {
	ctx := context.Background()
	assert.Equal(t, "", GetTraceID(ctx))
}

func TestSecurityHeadersMiddleware_DefaultHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(SecurityHeadersMiddleware())

	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	req, _ := http.NewRequest(http.MethodGet, "/ping", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
	assert.Equal(t, "1; mode=block", w.Header().Get("X-XSS-Protection"))
	assert.Equal(t, "strict-origin-when-cross-origin", w.Header().Get("Referrer-Policy"))
	csp := w.Header().Get("Content-Security-Policy")
	assert.Contains(t, csp, "default-src 'self'")
	assert.Contains(t, csp, "script-src 'self';")
	assert.NotContains(t, csp, "script-src 'self' 'unsafe-inline'")
	assert.Contains(t, csp, "connect-src 'self';")
	assert.Contains(t, csp, "frame-ancestors 'none'")
	// Google Fonts must be reachable or the Geist/JetBrains Mono text and the
	// Material Symbols icon font fail to load (icons render as raw ligature text).
	assert.Contains(t, csp, "style-src 'self' 'unsafe-inline' https://fonts.googleapis.com")
	assert.Contains(t, csp, "font-src 'self' data: https://fonts.gstatic.com")
	assert.Empty(t, w.Header().Get("Strict-Transport-Security"))
}

func TestSecurityHeadersMiddleware_HSTSOnHTTPS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(SecurityHeadersMiddleware())

	r.GET("/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	req, _ := http.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "max-age=31536000; includeSubDomains", w.Header().Get("Strict-Transport-Security"))
}

func TestMaxBodySizeMiddleware_EnforcesLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/upload", MaxBodySizeMiddleware(10), func(c *gin.Context) {
		buf := make([]byte, 20)
		_, err := c.Request.Body.Read(buf)
		if err != nil && err.Error() == "http: request body too large" {
			c.String(http.StatusRequestEntityTooLarge, "too large")
			return
		}
		c.String(http.StatusOK, "ok")
	})

	// Under limit
	reqSmall, _ := http.NewRequest(http.MethodPost, "/upload", strings.NewReader("12345"))
	wSmall := httptest.NewRecorder()
	r.ServeHTTP(wSmall, reqSmall)
	assert.Equal(t, http.StatusOK, wSmall.Code)

	// Over limit
	reqLarge, _ := http.NewRequest(http.MethodPost, "/upload", strings.NewReader("12345678901234567890"))
	wLarge := httptest.NewRecorder()
	r.ServeHTTP(wLarge, reqLarge)
	assert.Equal(t, http.StatusRequestEntityTooLarge, wLarge.Code)
}

func TestSameOriginMiddleware_AndRequireJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api", SameOriginMiddleware())
	api.GET("/read", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	api.POST("/mutate", RequireJSONContentTypeMiddleware(), func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	tests := []struct {
		name        string
		method      string
		path        string
		host        string
		fetchSite   string
		origin      string
		contentType string
		wantStatus  int
	}{
		{"GET allows cross-site", http.MethodGet, "/api/read", "app.example.com", "cross-site", "https://evil.com", "", http.StatusOK},
		{"POST same-origin with JSON passes", http.MethodPost, "/api/mutate", "app.example.com", "same-origin", "https://app.example.com", "application/json", http.StatusOK},
		{"POST same-origin with charset JSON passes", http.MethodPost, "/api/mutate", "app.example.com", "same-origin", "https://app.example.com", "application/json; charset=utf-8", http.StatusOK},
		{"POST cross-site Sec-Fetch-Site blocked", http.MethodPost, "/api/mutate", "app.example.com", "cross-site", "https://evil.com", "application/json", http.StatusForbidden},
		{"POST mismatched Origin blocked", http.MethodPost, "/api/mutate", "app.example.com", "", "https://evil.com", "application/json", http.StatusForbidden},
		{"POST null Origin blocked", http.MethodPost, "/api/mutate", "app.example.com", "", "null", "application/json", http.StatusForbidden},
		{"POST text/plain simple-request bypass blocked", http.MethodPost, "/api/mutate", "app.example.com", "same-origin", "https://app.example.com", "text/plain", http.StatusUnsupportedMediaType},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
			req.Host = tc.host
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			assert.Equal(t, tc.wantStatus, w.Code)
		})
	}
}

func TestNoStoreCacheMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api", NoStoreCacheMiddleware())
	api.GET("/sensitive", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	api.GET("/stream", func(c *gin.Context) {
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.String(http.StatusOK, "data: hi\n\n")
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sensitive", nil))
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	wSSE := httptest.NewRecorder()
	r.ServeHTTP(wSSE, httptest.NewRequest(http.MethodGet, "/api/stream", nil))
	assert.Equal(t, "no-cache", wSSE.Header().Get("Cache-Control"))
}

func TestStructuredLogMiddleware_RedactsAuthCallbackQueryPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	r := gin.New()
	r.Use(StructuredLogMiddleware())
	r.GET("/auth/callback", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/auth/callback/extra", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/api/holdings", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, p := range []string{
		"/auth/callback?user_id_validation_state=secret1",
		"/auth/callback/extra?code=secret2",
		"/api/holdings?user_id=demo_user",
	} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 log lines, got %d: %s", len(lines), buf.String())
	}
	var e0, e1, e2 map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &e0)
	_ = json.Unmarshal([]byte(lines[1]), &e1)
	_ = json.Unmarshal([]byte(lines[2]), &e2)
	assert.Equal(t, "/auth/callback", e0["path"])
	assert.Equal(t, "/auth/callback/extra", e1["path"])
	assert.Equal(t, "/api/holdings?user_id=demo_user", e2["path"])
}
