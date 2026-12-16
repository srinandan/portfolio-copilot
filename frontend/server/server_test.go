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
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"portfolio-copilot/pkg/documentai"
)

func TestNewServer_WithProjectID(t *testing.T) {
	t.Setenv("REQUIRE_IAP", "")
	t.Setenv("FIRESTORE_PROJECT_ID", "test-project-id")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("PROJECT_ID", "")
	t.Setenv("FIRESTORE_EMULATOR_HOST", "")
	t.Setenv("DOCUMENT_AI_PROCESSOR_ID", "")
	t.Setenv("DOCUMENT_AI_PROJECT_ID", "")
	t.Setenv("BROKER_KMS_KEY_NAME", "")
	// Point ADC at a nonexistent file so client constructors fail fast without
	// reading host credentials or probing the metadata server.
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "missing-adc.json"))

	srv := NewServer()
	if srv == nil {
		t.Fatalf("expected NewServer to return non-nil")
	}
	defer func() { _ = srv.Close() }()

	if got := os.Getenv("PROJECT_ID"); got != "test-project-id" {
		t.Errorf("PROJECT_ID = %q, want %q", got, "test-project-id")
	}
	if srv.Store != nil {
		t.Errorf("expected nil Store without valid ADC, got %T", srv.Store)
	}
	if srv.BQRunner != nil {
		t.Errorf("expected nil BQRunner without valid ADC, got %T", srv.BQRunner)
	}
}

func TestNewServer_RequireIAPDisablesMocks(t *testing.T) {
	t.Setenv("REQUIRE_IAP", "true")
	t.Setenv("FIRESTORE_PROJECT_ID", "")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("PROJECT_ID", "")
	t.Setenv("DOCUMENT_AI_PROCESSOR_ID", "")
	t.Setenv("DOCUMENT_AI_PROJECT_ID", "")
	t.Setenv("SEC_EDGAR_USER_AGENT", "")
	t.Setenv("ALPACA_API_KEY_ID", "")
	t.Setenv("ALPACA_API_SECRET", "")

	srv := NewServer()
	defer func() { _ = srv.Close() }()
	if !srv.RequireIAP {
		t.Fatal("expected RequireIAP=true")
	}
	if srv.Store != nil {
		t.Errorf("expected nil Store when project is unset, got %T", srv.Store)
	}
	if srv.DocAIParser != nil {
		t.Errorf("expected nil DocAIParser in REQUIRE_IAP=true mode, got %T", srv.DocAIParser)
	}
	if srv.Fundamentals != nil {
		t.Errorf("expected nil Fundamentals in REQUIRE_IAP=true mode, got %T", srv.Fundamentals)
	}
	if srv.Quotes == nil {
		t.Fatal("expected non-nil Quotes client")
	}
	if _, err := srv.Quotes.GetQuote(context.Background(), "AAPL"); err == nil {
		t.Error("expected Quotes.GetQuote to fail closed without mock fallback in REQUIRE_IAP=true mode")
	}
}

func TestServer_Close(t *testing.T) {
	t.Run("closes BQRunner cleanly", func(t *testing.T) {
		bq := newMockBQRunner()
		srv := &Server{
			Store:       nil,
			BQRunner:    bq,
			DocAIParser: documentai.NewMockW2Parser(),
		}
		if err := srv.Close(); err != nil {
			t.Errorf("expected srv.Close() to succeed, got %v", err)
		}
		if !bq.closed {
			t.Errorf("expected srv.Close() to close BQRunner")
		}
	})

	t.Run("propagates BQRunner close error", func(t *testing.T) {
		bq := newMockBQRunner()
		bq.closeErr = errors.New("bq close failed")
		srv := &Server{
			BQRunner:    bq,
			DocAIParser: documentai.NewMockW2Parser(),
		}
		err := srv.Close()
		if err == nil || !strings.Contains(err.Error(), "bigquery: bq close failed") {
			t.Errorf("expected bigquery close error, got %v", err)
		}
	})
}

func TestNewHTTPServer_TimeoutsAndGracefulShutdown(t *testing.T) {
	httpSrv := newHTTPServer("8080", http.NewServeMux())
	if httpSrv.WriteTimeout != 0 {
		t.Errorf("WriteTimeout = %v, want 0 so SSE streaming is never cut off", httpSrv.WriteTimeout)
	}

	// Verify serveWithGracefulShutdown exits cleanly when sigCtx is cancelled.
	httpSrv.Addr = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := serveWithGracefulShutdown(ctx, httpSrv, serverShutdownTimeout); err != nil {
		t.Errorf("expected clean shutdown on cancelled signal context, got %v", err)
	}
}
