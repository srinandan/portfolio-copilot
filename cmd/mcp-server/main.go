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
	"slices"
	"strings"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"portfolio-copilot/pkg/bigquery"
	"portfolio-copilot/pkg/brokercrypto"
	"portfolio-copilot/pkg/market"
	"portfolio-copilot/pkg/mcpserver"
	"portfolio-copilot/pkg/store"
)

func main() {
	printToolSpec := flag.Bool("print-tool-spec", false, "Print the MCP tools/list JSON spec for Agent Registry registration and exit")
	modeFlag := flag.String("mode", firstNonEmpty(os.Getenv("MCP_MODE"), string(mcpserver.ModeAdvisory)), "MCP server mode: advisory or spending")
	flag.Parse()

	mode, err := mcpserver.ParseMode(*modeFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}

	if *printToolSpec {
		srv := mcpserver.New(mcpserver.Dependencies{Mode: mode})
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

	if err := validateMCPAuthConfig(os.Getenv, mode); err != nil {
		slog.Error("invalid MCP auth configuration", "mode", mode, "error", err)
		os.Exit(1)
	}
	if err := validateAdvisoryMarketConfig(os.Getenv, mode); err != nil {
		slog.Error("invalid MCP market data configuration", "mode", mode, "error", err)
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
	var brokerCreds mcpserver.BrokerCredentialReader
	var brokerDecrypter mcpserver.BrokerCredentialDecrypter
	var closeStore func() error
	var spendingService mcpserver.SpendingQuerier
	var fundamentals market.FundamentalsProvider
	var quotes market.QuoteProvider

	if mode == mcpserver.ModeAdvisory {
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
				brokerCreds = client
				closeStore = client.Close
				slog.Info("connected to read-only Firestore store", "project_id", projectID)
			}
		} else {
			slog.Warn("no PROJECT_ID configured; running without Firestore")
		}

		allowMockFallback := allowMCPMockFallback(os.Getenv)
		fundamentals, quotes = newAdvisoryMarketProviders(os.Getenv, allowMockFallback)
		if kmsKeyName := strings.TrimSpace(os.Getenv("BROKER_KMS_KEY_NAME")); kmsKeyName != "" {
			cipher, err := brokercrypto.NewCloudKMSCipher(ctx, kmsKeyName)
			if err != nil {
				slog.Error("failed to initialize Cloud KMS cipher for per-user Alpaca quotes", "error", err)
				os.Exit(1)
			}
			brokerDecrypter = cipher
			slog.Info("configured Cloud KMS cipher for per-user Alpaca quote credentials", "kms_key", kmsKeyName)
		} else if !allowMockFallback {
			slog.Warn("BROKER_KMS_KEY_NAME not set; per-user Alpaca quote lookup from Firestore is disabled")
		}
	} else {
		bqProjectID := firstNonEmpty(os.Getenv("BIGQUERY_PROJECT_ID"), os.Getenv("GOOGLE_CLOUD_PROJECT"), os.Getenv("PROJECT_ID"))
		bqDataset := firstNonEmpty(os.Getenv("BIGQUERY_DATASET"), bigquery.DefaultDataset)
		if bqProjectID != "" {
			oboClient, err := bigquery.NewOBOClient(ctx, bqProjectID, bqDataset)
			if err != nil {
				slog.Warn("failed to initialize BigQuery OBO client; spending tools will return errors", "error", err)
			} else {
				spendingService = oboClient
				slog.Info("configured BigQuery OBO client", "project_id", bqProjectID, "dataset", bqDataset)
			}
		} else {
			slog.Warn("no BIGQUERY_PROJECT_ID configured; running without BigQuery OBO client")
		}
	}
	if closeStore != nil {
		defer func() {
			if err := closeStore(); err != nil {
				slog.Error("close Firestore store failed", "error", err)
			}
		}()
	}

	enforceOBO := strings.EqualFold(strings.TrimSpace(os.Getenv("ENFORCE_OBO_AUTH")), "true")
	if mode == mcpserver.ModeSpending {
		enforceOBO = true
	}

	allowHeadless := mode == mcpserver.ModeAdvisory && !strings.EqualFold(strings.TrimSpace(os.Getenv("ALLOW_HEADLESS_IAM_CALLERS")), "false")
	allowedClientIDs := parseCSVEnv(os.Getenv("OBO_ALLOWED_CLIENT_IDS"))
	requiredScopes := resolveRequiredOBOScopes(os.Getenv, mode)
	var tokenVerifier mcpserver.TokenVerifier
	if enforceOBO {
		tokenVerifier = mcpserver.NewGoogleTokenInfoVerifier(mcpserver.TokenInfoVerifierConfig{
			AllowedClientIDs: allowedClientIDs,
			RequiredScopes:   requiredScopes,
		})
	}
	var scopeSecret []byte
	var allowedHeadless []string
	var headlessVerifier mcpserver.HeadlessCallerVerifier
	if mode == mcpserver.ModeAdvisory {
		scopeSecret = []byte(strings.TrimSpace(os.Getenv("REVIEWER_SCOPE_HMAC_KEY")))
		allowedHeadless = parseCSVEnv(os.Getenv("ALLOWED_HEADLESS_IAM_SUBJECTS"))
		if len(allowedHeadless) > 0 {
			headlessVerifier = mcpserver.NewGoogleOIDCVerifier(os.Getenv("MCP_OIDC_AUDIENCE"))
		}
	}
	slog.Info("configured MCP OBO identity enforcement",
		"mode", mode,
		"enforce_obo_auth", enforceOBO,
		"allow_headless_iam_callers", allowHeadless,
		"reviewer_scope_enforced", len(scopeSecret) > 0,
		"allowed_headless_subjects_count", len(allowedHeadless),
		"obo_allowed_client_ids_count", len(allowedClientIDs),
		"obo_required_scopes_count", len(requiredScopes),
	)

	srv := mcpserver.New(mcpserver.Dependencies{
		Mode:                    mode,
		Store:                   readStore,
		BrokerCreds:             brokerCreds,
		BrokerDecrypter:         brokerDecrypter,
		SpendingService:         spendingService,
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
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      55 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("starting MCP server", "mode", mode, "addr", httpSrv.Addr, "read_only", true)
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
		slog.Info("shutting down MCP server", "mode", mode, "signal", sig.String())
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			slog.Error("graceful shutdown failed", "error", err)
			os.Exit(1)
		}
	}
}

func resolveRequiredOBOScopes(getenv func(string) string, mode mcpserver.Mode) []string {
	scopes := parseCSVEnv(getenv("OBO_REQUIRED_SCOPES"))
	if len(scopes) == 0 && mode == mcpserver.ModeSpending {
		return mcpserver.DefaultRequiredSpendingOBOScopes()
	}
	return scopes
}

func validateMCPAuthConfig(getenv func(string) string, mode mcpserver.Mode) error {
	if strings.TrimSpace(getenv("K_SERVICE")) == "" {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(getenv("ENFORCE_OBO_AUTH")), "true") {
		return fmt.Errorf("refusing to start on Cloud Run: ENFORCE_OBO_AUTH must be set to true")
	}
	if len(parseCSVEnv(getenv("OBO_ALLOWED_CLIENT_IDS"))) == 0 {
		return fmt.Errorf("refusing to start on Cloud Run: OBO_ALLOWED_CLIENT_IDS must be set")
	}
	if mode == mcpserver.ModeSpending {
		if strings.EqualFold(strings.TrimSpace(getenv("ALLOW_HEADLESS_IAM_CALLERS")), "true") {
			return fmt.Errorf("refusing to start spending MCP on Cloud Run: ALLOW_HEADLESS_IAM_CALLERS must not be true")
		}
		scopes := resolveRequiredOBOScopes(getenv, mode)
		if !slices.Contains(scopes, mcpserver.BigQueryReadOnlyScope) {
			return fmt.Errorf("refusing to start spending MCP on Cloud Run: OBO_REQUIRED_SCOPES must include %s", mcpserver.BigQueryReadOnlyScope)
		}
	}
	return nil
}

func validateAdvisoryMarketConfig(getenv func(string) string, mode mcpserver.Mode) error {
	if mode != mcpserver.ModeAdvisory {
		return nil
	}
	hasKey := strings.TrimSpace(getenv("ALPACA_API_KEY_ID")) != ""
	hasSecret := strings.TrimSpace(getenv("ALPACA_API_SECRET")) != ""
	if hasKey != hasSecret {
		return fmt.Errorf("ALPACA_API_KEY_ID and ALPACA_API_SECRET must both be set or both be unset")
	}
	if kmsKey := strings.TrimSpace(getenv("BROKER_KMS_KEY_NAME")); kmsKey != "" {
		if err := brokercrypto.ValidateKMSKeyName(kmsKey); err != nil {
			return err
		}
	}
	rawUA := getenv("SEC_EDGAR_USER_AGENT")
	if rawUA != "" {
		if err := market.ValidateSECUserAgent(rawUA); err != nil {
			return err
		}
	}
	if strings.TrimSpace(getenv("K_SERVICE")) != "" && strings.TrimSpace(rawUA) == "" {
		return fmt.Errorf("refusing to start advisory MCP on Cloud Run: SEC_EDGAR_USER_AGENT must be set (for example, \"PortfolioCopilot you@example.com\")")
	}
	return nil
}

func newAdvisoryMarketProviders(getenv func(string) string, allowMockFallback bool) (market.FundamentalsProvider, market.QuoteProvider) {
	var fundamentals market.FundamentalsProvider
	if ua := strings.TrimSpace(getenv("SEC_EDGAR_USER_AGENT")); ua != "" {
		if !strings.Contains(ua, "@") {
			slog.Warn("SEC_EDGAR_USER_AGENT does not appear to contain a contact email; SEC fair-access policy requires 'AppName contact@domain'")
		}
		edgar := market.NewEdgarFundamentalsProvider(market.NewSECEdgarClient(market.SECEdgarConfig{UserAgent: ua}))
		fundamentals = market.NewCachedFundamentalsProvider(edgar, market.NewInMemoryTTLCache(market.DefaultCacheTTL, nil))
		slog.Info("configured cached SEC EDGAR fundamentals provider")
	} else if !allowMockFallback {
		slog.Warn("no SEC_EDGAR_USER_AGENT set; equity fundamentals disabled because mock fallback is off")
	} else {
		fundamentals = market.NewMockFundamentalsProvider(nil)
		slog.Info("no SEC_EDGAR_USER_AGENT set; using MockFundamentalsProvider for local dev")
	}

	apiKey := strings.TrimSpace(getenv("ALPACA_API_KEY_ID"))
	apiSecret := strings.TrimSpace(getenv("ALPACA_API_SECRET"))
	if apiKey != "" && apiSecret != "" {
		slog.Info("configured fallback Alpaca market-data quote credentials from env", "allow_mock_fallback", allowMockFallback)
	} else if !allowMockFallback {
		slog.Info("configured Alpaca quote client for per-user BYO credentials (mock fallback disabled)")
	} else {
		slog.Info("ALPACA_API_KEY_ID/ALPACA_API_SECRET not set; Alpaca quote client will fall back to mock prices for local dev")
	}
	quotes := market.NewAlpacaQuoteClient(market.AlpacaQuoteConfig{
		APIKeyID:          apiKey,
		APISecret:         apiSecret,
		AllowMockFallback: allowMockFallback,
	})
	return fundamentals, quotes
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
