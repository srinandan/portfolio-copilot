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

package market

import (
	"context"
	"strings"
	"time"

	"portfolio-copilot/pkg/contracts"
)

// FundamentalsProvider returns normalized company fundamentals for a ticker.
type FundamentalsProvider interface {
	GetFundamentals(ctx context.Context, ticker string) (*contracts.FundamentalsSnapshot, error)
}

// EdgarFundamentalsProvider backs FundamentalsProvider with SEC EDGAR.
type EdgarFundamentalsProvider struct {
	client *SECEdgarClient
}

// NewEdgarFundamentalsProvider wraps an SECEdgarClient (or builds a default one if nil).
func NewEdgarFundamentalsProvider(client *SECEdgarClient) *EdgarFundamentalsProvider {
	if client == nil {
		client = NewSECEdgarClient(SECEdgarConfig{})
	}
	return &EdgarFundamentalsProvider{client: client}
}

// GetFundamentals fetches and normalizes SEC EDGAR fundamentals for ticker.
func (p *EdgarFundamentalsProvider) GetFundamentals(ctx context.Context, ticker string) (*contracts.FundamentalsSnapshot, error) {
	return p.client.GetFundamentals(ctx, ticker)
}

// MockFundamentalsProvider returns deterministic offline fundamentals for dev and tests.
type MockFundamentalsProvider struct {
	Custom *contracts.FundamentalsSnapshot
}

// NewMockFundamentalsProvider returns a deterministic offline provider.
func NewMockFundamentalsProvider(custom *contracts.FundamentalsSnapshot) *MockFundamentalsProvider {
	return &MockFundamentalsProvider{Custom: custom}
}

// GetFundamentals returns the custom snapshot (with ticker updated) or a 3-year mock snapshot.
func (p *MockFundamentalsProvider) GetFundamentals(_ context.Context, ticker string) (*contracts.FundamentalsSnapshot, error) {
	upper := strings.ToUpper(strings.TrimSpace(ticker))
	if p.Custom != nil {
		cp := *p.Custom
		cp.Ticker = upper
		return &cp, nil
	}
	return mockSnapshot(upper), nil
}

func fptr(v float64) *float64 { return &v }
func sptr(s string) *string   { return &s }

func mockSnapshot(ticker string) *contracts.FundamentalsSnapshot {
	return &contracts.FundamentalsSnapshot{
		Ticker:            ticker,
		CompanyName:       sptr("Mock Corporation"),
		CIK:               sptr("0000000000"),
		Currency:          "USD",
		LatestPriceUSD:    fptr(225.0),
		SharesOutstanding: fptr(15115823000.0),
		Source:            contracts.FundamentalsSourceMock,
		AsOf:              time.Now().UTC(),
		Periods: []contracts.FinancialPeriod{
			{
				FiscalYear:            2024,
				PeriodType:            contracts.FiscalPeriodAnnual,
				PeriodEnd:             sptr("2024-09-28"),
				RevenueUSD:            fptr(391035000000.0),
				NetIncomeUSD:          fptr(93736000000.0),
				OperatingIncomeUSD:    fptr(123216000000.0),
				OperatingCashFlowUSD:  fptr(118254000000.0),
				CapitalExpenditureUSD: fptr(9447000000.0),
				FreeCashFlowUSD:       fptr(108807000000.0),
				TotalDebtUSD:          fptr(106629000000.0),
				CashAndEquivalentsUSD: fptr(29943000000.0),
				TotalAssetsUSD:        fptr(364980000000.0),
				TotalEquityUSD:        fptr(56950000000.0),
				SharesDiluted:         fptr(15408095000.0),
			},
			{
				FiscalYear:            2023,
				PeriodType:            contracts.FiscalPeriodAnnual,
				PeriodEnd:             sptr("2023-09-30"),
				RevenueUSD:            fptr(383285000000.0),
				NetIncomeUSD:          fptr(96995000000.0),
				OperatingIncomeUSD:    fptr(114301000000.0),
				OperatingCashFlowUSD:  fptr(110543000000.0),
				CapitalExpenditureUSD: fptr(10959000000.0),
				FreeCashFlowUSD:       fptr(99584000000.0),
				TotalDebtUSD:          fptr(111088000000.0),
				CashAndEquivalentsUSD: fptr(29965000000.0),
				TotalAssetsUSD:        fptr(352583000000.0),
				TotalEquityUSD:        fptr(62146000000.0),
				SharesDiluted:         fptr(15812547000.0),
			},
			{
				FiscalYear:            2022,
				PeriodType:            contracts.FiscalPeriodAnnual,
				PeriodEnd:             sptr("2022-09-24"),
				RevenueUSD:            fptr(394328000000.0),
				NetIncomeUSD:          fptr(99803000000.0),
				OperatingIncomeUSD:    fptr(119437000000.0),
				OperatingCashFlowUSD:  fptr(122151000000.0),
				CapitalExpenditureUSD: fptr(10708000000.0),
				FreeCashFlowUSD:       fptr(111443000000.0),
				TotalDebtUSD:          fptr(120069000000.0),
				CashAndEquivalentsUSD: fptr(23646000000.0),
				TotalAssetsUSD:        fptr(352755000000.0),
				TotalEquityUSD:        fptr(50672000000.0),
				SharesDiluted:         fptr(16325819000.0),
			},
		},
	}
}
