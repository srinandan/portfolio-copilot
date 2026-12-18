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
	"reflect"
	"testing"
)

func TestValidateMCPAuthConfig(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantErr bool
	}{
		{
			name:    "local dev without ENFORCE_OBO_AUTH passes",
			env:     map[string]string{},
			wantErr: false,
		},
		{
			name:    "local dev with ENFORCE_OBO_AUTH=false passes",
			env:     map[string]string{"ENFORCE_OBO_AUTH": "false"},
			wantErr: false,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH unset fails",
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp"},
			wantErr: true,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH=false fails",
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "false"},
			wantErr: true,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH=true passes",
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "true"},
			wantErr: false,
		},
		{
			name:    "Cloud Run with ENFORCE_OBO_AUTH=TRUE passes",
			env:     map[string]string{"K_SERVICE": "portfolio-copilot-advisory-mcp", "ENFORCE_OBO_AUTH": "TRUE"},
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateMCPAuthConfig(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateMCPAuthConfig() err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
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
