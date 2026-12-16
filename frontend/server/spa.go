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
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

// setupSPARoutes mounts SPA static file serving with client-side history mode fallback.
// When staticDir is empty, it checks os.Getenv("STATIC_DIR") and common paths (/app/dist, ./frontend/dist, ./dist).
func setupSPARoutes(r *gin.Engine, staticDir string) {
	if staticDir == "" {
		staticDir = os.Getenv("STATIC_DIR")
	}
	if staticDir == "" {
		for _, candidate := range []string{"/app/dist", "./frontend/dist", "./dist"} {
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				staticDir = candidate
				break
			}
		}
	}
	if staticDir == "" {
		slog.Info("no static directory found, SPA serving disabled")
		return
	}
	root, err := os.OpenRoot(staticDir)
	if err != nil {
		slog.Warn("failed to open SPA static root; SPA serving disabled", "dir", staticDir, "error", err)
		return
	}
	slog.Info("serving SPA static files", "dir", staticDir)

	r.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path

		// Never handle /api/* or /health with the SPA fallback
		if strings.HasPrefix(reqPath, "/api/") || reqPath == "/health" {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}

		relPath := strings.TrimPrefix(filepath.Clean("/"+reqPath), "/")
		if relPath != "" {
			for _, seg := range strings.Split(relPath, "/") {
				if strings.HasPrefix(seg, ".") {
					c.Status(http.StatusNotFound)
					return
				}
			}
			if info, err := root.Stat(relPath); err == nil && !info.IsDir() {
				c.FileFromFS(relPath, http.FS(root.FS()))
				return
			}
		}

		// If the requested path has a file extension (e.g. .js, .css, .png) and doesn't exist,
		// return 404 rather than index.html so browsers don't try to parse HTML as scripts.
		if strings.Contains(filepath.Base(reqPath), ".") {
			c.Status(http.StatusNotFound)
			return
		}

		// Client-side routing fallback: serve index.html
		if data, err := root.ReadFile("index.html"); err == nil {
			c.Data(http.StatusOK, "text/html; charset=utf-8", data)
			return
		}

		c.JSON(http.StatusNotFound, gin.H{"error": "index.html not found"})
	})
}
