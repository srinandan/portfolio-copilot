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
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"portfolio-copilot/pkg/market"
	"portfolio-copilot/pkg/mcpserver"
	"portfolio-copilot/pkg/store"
)

func main() {
	printToolSpec := flag.Bool("print-tool-spec", false, "Print the MCP tools/list JSON spec for Agent Registry registration and exit")
	flag.Parse()

	if *printToolSpec {
		srv := mcpserver.New(mcpserver.Dependencies{})
		b, err := json.Marshal(srv.ToolSpec())
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshal tool spec: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(b))
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	if err := validateMCPAuthConfig(os.Getenv); err != nil {
		slog.Error("invalid MCP auth configuration", "error", err)
		os.Exit(1)
	}

	// Install W3C trace context propagator so incoming traceparent headers from
	// agent-harness's loopback MCP proxy propagate into Firestore child spans.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	ctx := context.Background()
	var readStore mcpserver.ReadStore
	var closeStore func() error

	projectID := firstNonEmpty(os.Getenv("FIRESTORE_PROJECT_ID"), os.Getenv("GOOGLE_CLOUD_PROJECT"), os.Getenv("PROJECT_ID"))
	if projectID != "" {
		if os.Getenv("PROJECT_ID") == "" {
			_ = os.Setenv("PROJECT_ID", projectID)
		}
		client, err := store.NewClient(ctx)
		if err != nil {
			slog.Warn("failed to initialize Firestore client; store-backed tools will return errors", "error", err)
		} else {
			readStore = client
			closeStore = client.Close
			slog.Info("connected to read-only Firestore store", "project_id", projectID)
		}
	} else {
		slog.Warn("no PROJECT_ID configured; running without Firestore")
	}
	if closeStore != nil {
		defer func() {
			if err := closeStore(); err != nil {
				slog.Error("close Firestore store failed", "error", err)
			}
		}()
	}

	enforceOBO := strings.EqualFold(strings.TrimSpace(os.Getenv("ENFORCE_OBO_AUTH")), "true")
	allowMockFallback := allowMCPMockFallback(os.Getenv)

	var fundamentals market.FundamentalsProvider
	if strings.TrimSpace(os.Getenv("SEC_EDGAR_USER_AGENT")) != "" {
		edgar := market.NewEdgarFundamentalsProvider(market.NewSECEdgarClient(market.SECEdgarConfig{}))
		fundamentals = market.NewCachedFundamentalsProvider(edgar, market.NewInMemoryTTLCache(market.DefaultCacheTTL, nil))
		slog.Info("configured cached SEC EDGAR fundamentals provider")
	} else {
		fundamentals = market.NewMockFundamentalsProvider(nil)
		slog.Info("no SEC_EDGAR_USER_AGENT set; using MockFundamentalsProvider")
	}
	quotes := market.NewAlpacaQuoteClient(market.AlpacaQuoteConfig{AllowMockFallback: allowMockFallback})

	allowHeadless := !strings.EqualFold(strings.TrimSpace(os.Getenv("ALLOW_HEADLESS_IAM_CALLERS")), "false")
	allowedClientIDs := parseCSVEnv(os.Getenv("OBO_ALLOWED_CLIENT_IDS"))
	requiredScopes := parseCSVEnv(os.Getenv("OBO_REQUIRED_SCOPES"))
	if enforceOBO && len(allowedClientIDs) == 0 && strings.TrimSpace(os.Getenv("K_SERVICE")) != "" {
		slog.Warn("OBO_ALLOWED_CLIENT_IDS is unset on Cloud Run; aud/azp client pinning is disabled until configured")
	}
	var tokenVerifier mcpserver.TokenVerifier
	if enforceOBO {
		tokenVerifier = mcpserver.NewGoogleTokenInfoVerifier(mcpserver.TokenInfoVerifierConfig{
			AllowedClientIDs: allowedClientIDs,
			RequiredScopes:   requiredScopes,
		})
	}
	scopeSecret := []byte(strings.TrimSpace(os.Getenv("REVIEWER_SCOPE_HMAC_KEY")))
	allowedHeadless := parseCSVEnv(os.Getenv("ALLOWED_HEADLESS_IAM_SUBJECTS"))
	var headlessVerifier mcpserver.HeadlessCallerVerifier
	if len(allowedHeadless) > 0 {
		headlessVerifier = mcpserver.NewGoogleOIDCVerifier(os.Getenv("MCP_OIDC_AUDIENCE"))
	}
	slog.Info("configured MCP OBO identity enforcement",
		"enforce_obo_auth", enforceOBO,
		"allow_headless_iam_callers", allowHeadless,
		"reviewer_scope_enforced", len(scopeSecret) > 0,
		"allowed_headless_subjects_count", len(allowedHeadless),
		"obo_allowed_client_ids_count", len(allowedClientIDs),
	)

	srv := mcpserver.New(mcpserver.Dependencies{
		Store:                   readStore,
		Fundamentals:            fundamentals,
		Quotes:                  quotes,
		EnforceOBOAuth:          enforceOBO,
		AllowHeadlessIAMCallers: allowHeadless,
		TokenVerifier:           tokenVerifier,
		ReviewerScopeSecret:     scopeSecret,
		AllowedHeadlessSubjects: allowedHeadless,
		HeadlessVerifier:        headlessVerifier,
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	httpSrv := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("starting portfolio-copilot-advisory-mcp server", "addr", httpSrv.Addr, "read_only", true)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	case sig := <-sigCh:
		slog.Info("shutting down portfolio-copilot-advisory-mcp", "signal", sig.String())
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			slog.Error("graceful shutdown failed", "error", err)
			os.Exit(1)
		}
	}
}

func validateMCPAuthConfig(getenv func(string) string) error {
	if strings.TrimSpace(getenv("K_SERVICE")) != "" && !strings.EqualFold(strings.TrimSpace(getenv("ENFORCE_OBO_AUTH")), "true") {
		return fmt.Errorf("refusing to start on Cloud Run: ENFORCE_OBO_AUTH must be set to true")
	}
	return nil
}

func allowMCPMockFallback(getenv func(string) string) bool {
	enforceOBO := strings.EqualFold(strings.TrimSpace(getenv("ENFORCE_OBO_AUTH")), "true")
	return !enforceOBO && strings.TrimSpace(getenv("K_SERVICE")) == ""
}

func parseCSVEnv(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(trimmed, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
