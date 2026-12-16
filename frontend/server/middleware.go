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
	"context"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// traceContextKey is used to store the trace ID in the request context
type traceContextKey struct{}

// InitLogger initializes the global slog logger based on the LOG_LEVEL env var.
func InitLogger() {
	logLevelStr := strings.ToUpper(os.Getenv("LOG_LEVEL"))
	var level slog.Level

	switch logLevelStr {
	case "DEBUG":
		level = slog.LevelDebug
	case "WARN", "WARNING":
		level = slog.LevelWarn
	case "ERROR":
		level = slog.LevelError
	case "INFO":
		fallthrough
	default:
		// Default to INFO in production, or if not specified.
		level = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{
		Level: level,
		// Map standard keys to GCP Cloud Logging keys if needed,
		// but GCP usually parses standard JSON logs fine.
		// We can add GCP specific keys like "severity" via ReplaceAttr if needed.
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.LevelKey {
				// GCP expects "severity" instead of "level".
				a.Key = "severity"
			}
			return a
		},
	}

	handler := slog.NewJSONHandler(os.Stdout, opts)
	logger := slog.New(handler)
	slog.SetDefault(logger)
}

// StructuredLogMiddleware is a Gin middleware that handles structured logging
// and trace propagation.
func StructuredLogMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()

		// Extract trace IDs
		traceID := c.GetHeader("X-Cloud-Trace-Context")
		if traceID == "" {
			traceID = c.GetHeader("traceparent")
		}
		if traceID == "" {
			traceID = c.GetHeader("X-Request-ID")
		}

		// Inject traceID into Go context if present
		if traceID != "" {
			ctx := context.WithValue(c.Request.Context(), traceContextKey{}, traceID)
			c.Request = c.Request.WithContext(ctx)
		}

		path := c.Request.URL.Path
		raw := c.Request.URL.RawQuery
		if raw != "" && !strings.HasPrefix(path, "/auth/callback") {
			path = path + "?" + raw
		}

		// Process request
		c.Next()

		// Log request details
		duration := time.Since(start)
		status := c.Writer.Status()

		logger := slog.Default()
		if traceID != "" {
			logger = logger.With("logging.googleapis.com/trace", traceID)
		}

		logger.InfoContext(c.Request.Context(), "HTTP Request",
			slog.String("method", c.Request.Method),
			slog.String("path", path),
			slog.Int("status", status),
			slog.Duration("duration", duration),
			slog.String("client_ip", c.ClientIP()),
			slog.String("error", c.Errors.ByType(gin.ErrorTypePrivate).String()),
		)
	}
}

// GetTraceID extracts the trace ID from the context, if any.
func GetTraceID(ctx context.Context) string {
	if val, ok := ctx.Value(traceContextKey{}).(string); ok {
		return val
	}
	return ""
}

// SecurityHeadersMiddleware attaches standard defensive HTTP headers to all responses.
func SecurityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("X-XSS-Protection", "1; mode=block")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		// Allow Google Fonts: the SPA's index.html pulls the Geist / JetBrains Mono
		// stylesheet from fonts.googleapis.com and the Material Symbols Outlined icon
		// font files from fonts.gstatic.com. Without these hosts whitelisted the
		// stylesheet and font faces are blocked, so body/mono text falls back to the
		// system stack and every material-symbols glyph renders as raw ligature text
		// (e.g. a spinning "progress_activity" instead of the spinner icon).
		c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; img-src 'self' data:; font-src 'self' data: https://fonts.gstatic.com; connect-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none';")

		if c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https" {
			c.Header("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}

		c.Next()
	}
}

// NoStoreCacheMiddleware sets Cache-Control: no-store on API responses so sensitive
// financial and identity payloads are not stored by browsers or shared caches.
// Streaming SSE handlers that run after this middleware may override it to no-cache.
func NoStoreCacheMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

// MaxBodySizeMiddleware limits the maximum readable size of the request body to prevent memory/disk exhaustion.
func MaxBodySizeMiddleware(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}

// SameOriginMiddleware blocks cross-site state-changing API requests (CSRF) using
// Fetch Metadata (Sec-Fetch-Site) and Origin host checks.
func SameOriginMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
			return
		}

		if fetchSite := strings.ToLower(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site"))); fetchSite != "" {
			if fetchSite != "same-origin" && fetchSite != "none" {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "cross-site request blocked"})
				return
			}
		}

		if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" {
			if strings.EqualFold(origin, "null") {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "null origin blocked"})
				return
			}
			parsed, err := url.Parse(origin)
			if err != nil || parsed.Host == "" {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "invalid origin header"})
				return
			}
			reqHost := strings.TrimSpace(c.Request.Host)
			fwdHost := strings.TrimSpace(c.GetHeader("X-Forwarded-Host"))
			if !strings.EqualFold(parsed.Host, reqHost) && (fwdHost == "" || !strings.EqualFold(parsed.Host, fwdHost)) {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "cross-origin request blocked"})
				return
			}
		}

		c.Next()
	}
}

// RequireJSONContentTypeMiddleware enforces Content-Type: application/json on JSON
// mutation endpoints so cross-site simple requests (e.g. text/plain) cannot reach
// Gin's JSON decoder.
func RequireJSONContentTypeMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		ct := strings.TrimSpace(c.GetHeader("Content-Type"))
		mediaType, _, err := mime.ParseMediaType(ct)
		if err != nil || !strings.EqualFold(mediaType, "application/json") {
			c.AbortWithStatusJSON(http.StatusUnsupportedMediaType, gin.H{"error": "Content-Type must be application/json"})
			return
		}
		c.Next()
	}
}
