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
	"reflect"
	"strings"
	"testing"

	"portfolio-copilot/pkg/market"
	"portfolio-copilot/pkg/mcpserver"
)

func TestValidateMCPAuthConfig(t *testing.T) {
	cases := []struct {
		name    string
		mode    mcpserver.Mode
		env     map[string]string
		wantErr bool
	}{
		{
			name:    "local dev without ENFORCE_OBO_AUTH passes",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{},
			wantErr: false,
		},
		{
			name:    "local dev with ENFORCE_OBO_AUTH=false passes",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"ENFORCE_OBO_AUTH": "false"},
			wantErr: false,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH unset fails",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp"},
			wantErr: true,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH=false fails",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "false"},
			wantErr: true,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH=true and OBO_ALLOWED_CLIENT_IDS unset fails",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "true"},
			wantErr: true,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH=true and blank OBO_ALLOWED_CLIENT_IDS fails",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "true", "OBO_ALLOWED_CLIENT_IDS": " , "},
			wantErr: true,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH=true and OBO_ALLOWED_CLIENT_IDS passes",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "true", "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com"},
			wantErr: false,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH=TRUE and OBO_ALLOWED_CLIENT_IDS passes",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "TRUE", "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com"},
			wantErr: false,
		},
		{
			name:    "spending Cloud Run without OBO_ALLOWED_CLIENT_IDS fails",
			mode:    mcpserver.ModeSpending,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-spending-mcp", "ENFORCE_OBO_AUTH": "true", "ALLOW_HEADLESS_IAM_CALLERS": "false"},
			wantErr: true,
		},
		{
			name:    "spending Cloud Run with default scopes and headless false passes",
			mode:    mcpserver.ModeSpending,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-spending-mcp", "ENFORCE_OBO_AUTH": "true", "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com", "ALLOW_HEADLESS_IAM_CALLERS": "false"},
			wantErr: false,
		},
		{
			name:    "spending Cloud Run with ALLOW_HEADLESS_IAM_CALLERS=true fails",
			mode:    mcpserver.ModeSpending,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-spending-mcp", "ENFORCE_OBO_AUTH": "true", "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com", "ALLOW_HEADLESS_IAM_CALLERS": "true"},
			wantErr: true,
		},
		{
			name:    "spending Cloud Run with custom scopes missing bigquery.readonly fails",
			mode:    mcpserver.ModeSpending,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-spending-mcp", "ENFORCE_OBO_AUTH": "true", "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com", "OBO_REQUIRED_SCOPES": "openid,https://www.googleapis.com/auth/userinfo.email"},
			wantErr: true,
		},
		{
			name:    "spending Cloud Run with custom scopes including bigquery.readonly passes",
			mode:    mcpserver.ModeSpending,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-spending-mcp", "ENFORCE_OBO_AUTH": "true", "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com", "OBO_REQUIRED_SCOPES": "openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/bigquery.readonly"},
			wantErr: false,
		},
		{
			name:    "spending Cloud Run without ENFORCE_OBO_AUTH fails",
			mode:    mcpserver.ModeSpending,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-spending-mcp"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateMCPAuthConfig(func(k string) string { return tc.env[k] }, tc.mode)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateMCPAuthConfig() err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestResolveRequiredOBOScopes(t *testing.T) {
	if got := resolveRequiredOBOScopes(func(string) string { return "" }, mcpserver.ModeAdvisory); got != nil {
		t.Fatalf("advisory default scopes = %v, want nil", got)
	}
	wantSpending := mcpserver.DefaultRequiredSpendingOBOScopes()
	if got := resolveRequiredOBOScopes(func(string) string { return "" }, mcpserver.ModeSpending); !reflect.DeepEqual(got, wantSpending) {
		t.Fatalf("spending default scopes = %v, want %v", got, wantSpending)
	}
}

func TestParseCSVEnv(t *testing.T) {
	got := parseCSVEnv(" client-a , , client-b ")
	want := []string{"client-a", "client-b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseCSVEnv() = %v, want %v", got, want)
	}
	if got := parseCSVEnv("   "); got != nil {
		t.Fatalf("parseCSVEnv(blank) = %v, want nil", got)
	}
}

func TestAllowMCPMockFallback(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{
			name: "local dev without ENFORCE_OBO_AUTH allows mock fallback",
			env:  map[string]string{},
			want: true,
		},
		{
			name: "local dev with ENFORCE_OBO_AUTH=false allows mock fallback",
			env:  map[string]string{"ENFORCE_OBO_AUTH": "false"},
			want: true,
		},
		{
			name: "ENFORCE_OBO_AUTH=true disables mock fallback",
			env:  map[string]string{"ENFORCE_OBO_AUTH": "true"},
			want: false,
		},
		{
			name: "ENFORCE_OBO_AUTH=TRUE disables mock fallback",
			env:  map[string]string{"ENFORCE_OBO_AUTH": " TRUE "},
			want: false,
		},
		{
			name: "Cloud Run K_SERVICE disables mock fallback even without ENFORCE_OBO_AUTH",
			env:  map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp"},
			want: false,
		},
		{
			name: "Cloud Run with ENFORCE_OBO_AUTH=true disables mock fallback",
			env:  map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "true"},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := allowMCPMockFallback(func(k string) string { return tc.env[k] }); got != tc.want {
				t.Fatalf("allowMCPMockFallback() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestValidateAdvisoryMarketConfig(t *testing.T) {
	cases := []struct {
		name    string
		mode    mcpserver.Mode
		env     map[string]string
		wantErr bool
	}{
		{
			name:    "spending mode ignores missing SEC EDGAR and partial Alpaca env",
			mode:    mcpserver.ModeSpending,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-spending-mcp", "ALPACA_API_KEY_ID": "only-key"},
			wantErr: false,
		},
		{
			name:    "advisory local dev allows unset SEC EDGAR and Alpaca",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{},
			wantErr: false,
		},
		{
			name:    "advisory rejects ALPACA_API_KEY_ID without secret",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"ALPACA_API_KEY_ID": "pk-test"},
			wantErr: true,
		},
		{
			name:    "advisory rejects ALPACA_API_SECRET without key",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"ALPACA_API_SECRET": "sec-test"},
			wantErr: true,
		},
		{
			name:    "advisory Cloud Run rejects missing SEC_EDGAR_USER_AGENT",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp"},
			wantErr: true,
		},
		{
			name:    "advisory Cloud Run rejects blank SEC_EDGAR_USER_AGENT",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "SEC_EDGAR_USER_AGENT": "   "},
			wantErr: true,
		},
		{
			name:    "advisory rejects SEC_EDGAR_USER_AGENT with newline",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"SEC_EDGAR_USER_AGENT": "App ops@example.com\nX-Injected: 1"},
			wantErr: true,
		},
		{
			name:    "advisory rejects SEC_EDGAR_USER_AGENT with carriage return or tab",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"SEC_EDGAR_USER_AGENT": "App\tops@example.com\r"},
			wantErr: true,
		},
		{
			name:    "advisory rejects SEC_EDGAR_USER_AGENT exceeding 256 bytes",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"SEC_EDGAR_USER_AGENT": "App " + strings.Repeat("a", 260)},
			wantErr: true,
		},
		{
			name:    "advisory rejects malformed BROKER_KMS_KEY_NAME",
			mode:    mcpserver.ModeAdvisory,
			env:     map[string]string{"BROKER_KMS_KEY_NAME": "not-a-kms-key"},
			wantErr: true,
		},
		{
			name:    "spending mode ignores malformed BROKER_KMS_KEY_NAME",
			mode:    mcpserver.ModeSpending,
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-spending-mcp", "BROKER_KMS_KEY_NAME": "not-a-kms-key"},
			wantErr: false,
		},
		{
			name: "advisory Cloud Run passes with SEC_EDGAR_USER_AGENT and valid BROKER_KMS_KEY_NAME",
			mode: mcpserver.ModeAdvisory,
			env: map[string]string{
				"K_SERVICE":            "portfolio-copilot-advisory-mcp",
				"SEC_EDGAR_USER_AGENT": "PortfolioCopilot ops@example.com",
				"BROKER_KMS_KEY_NAME":  "projects/example-proj/locations/us-central1/keyRings/portfolio-copilot/cryptoKeys/user-broker-credentials",
			},
			wantErr: false,
		},
		{
			name: "advisory Cloud Run passes with SEC_EDGAR_USER_AGENT and both Alpaca vars",
			mode: mcpserver.ModeAdvisory,
			env: map[string]string{
				"K_SERVICE":            "portfolio-copilot-advisory-mcp",
				"SEC_EDGAR_USER_AGENT": "PortfolioCopilot ops@example.com",
				"ALPACA_API_KEY_ID":    "pk-test",
				"ALPACA_API_SECRET":    "sec-test",
			},
			wantErr: false,
		},
		{
			name: "advisory Cloud Run passes with SEC_EDGAR_USER_AGENT and neither Alpaca var",
			mode: mcpserver.ModeAdvisory,
			env: map[string]string{
				"K_SERVICE":            "portfolio-copilot-advisory-mcp",
				"SEC_EDGAR_USER_AGENT": "PortfolioCopilot ops@example.com",
			},
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateAdvisoryMarketConfig(func(k string) string { return tc.env[k] }, tc.mode)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateAdvisoryMarketConfig() err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewAdvisoryMarketProviders(t *testing.T) {
	t.Setenv("SEC_EDGAR_USER_AGENT", "")
	t.Setenv("ALPACA_API_KEY_ID", "")
	t.Setenv("ALPACA_API_SECRET", "")

	t.Run("uses cached SEC EDGAR when user agent is set", func(t *testing.T) {
		env := map[string]string{"SEC_EDGAR_USER_AGENT": "PortfolioCopilot ops@example.com"}
		fundamentals, quotes := newAdvisoryMarketProviders(func(k string) string { return env[k] }, false)
		if _, ok := fundamentals.(*market.CachedFundamentalsProvider); !ok {
			t.Fatalf("fundamentals = %T, want *market.CachedFundamentalsProvider", fundamentals)
		}
		if _, err := quotes.GetQuote(context.Background(), "NVDA"); err == nil {
			t.Fatal("expected quote lookup without credentials to fail closed when mock fallback is disabled")
		}
	})

	t.Run("disables mock fundamentals and quotes when fallback is off", func(t *testing.T) {
		fundamentals, quotes := newAdvisoryMarketProviders(func(string) string { return "" }, false)
		if fundamentals != nil {
			t.Fatalf("fundamentals = %T, want nil", fundamentals)
		}
		if _, err := quotes.GetQuote(context.Background(), "NVDA"); err == nil {
			t.Fatal("expected quote lookup without credentials to fail closed")
		}
	})

	t.Run("uses mock fundamentals and quote fallback in local dev", func(t *testing.T) {
		fundamentals, quotes := newAdvisoryMarketProviders(func(string) string { return "" }, true)
		if _, ok := fundamentals.(*market.MockFundamentalsProvider); !ok {
			t.Fatalf("fundamentals = %T, want *market.MockFundamentalsProvider", fundamentals)
		}
		if price, err := quotes.GetQuote(context.Background(), "NVDA"); err != nil || price <= 0 {
			t.Fatalf("expected mock quote in local dev, got price=%v err=%v", price, err)
		}
	})
}
