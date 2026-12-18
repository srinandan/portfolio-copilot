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
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"portfolio-copilot/pkg/contracts"
)

const (
	DefaultSECDataBaseURL = "https://data.sec.gov"
	DefaultSECWWWBaseURL  = "https://www.sec.gov"
	companyTickersPath    = "/files/company_tickers.json"
	defaultSECUserAgent   = "portfolio-copilot (set SEC_EDGAR_USER_AGENT to a real contact)"
	maxSECPayloadBytes    = 32 << 20 // 32 MiB safety cap for large XBRL companyfacts JSON
	defaultSECTimeout     = 20 * time.Second
	maxSECUserAgentLen    = 256
	maxSECEntityNameBytes = 200
)

// ValidateSECUserAgent verifies that raw contains only printable ASCII characters
// (rejecting CR, LF, tabs, control characters, and DEL) and is at most 256 bytes.
// Callers must pass the untrimmed value so leading or trailing newlines are rejected.
func ValidateSECUserAgent(raw string) error {
	if len(raw) > maxSECUserAgentLen {
		return fmt.Errorf("SEC_EDGAR_USER_AGENT exceeds maximum length of %d bytes", maxSECUserAgentLen)
	}
	for _, r := range raw {
		if r < 0x20 || r > 0x7e {
			return fmt.Errorf("SEC_EDGAR_USER_AGENT must contain only printable ASCII characters (no newlines or control characters)")
		}
	}
	return nil
}

func isBidiControl(r rune) bool {
	return r == 0x061C || r == 0x200E || r == 0x200F ||
		(r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2066 && r <= 0x2069)
}

func sanitizeEntityName(raw string) string {
	cleaned := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || isBidiControl(r) {
			return -1
		}
		return r
	}, raw))
	if len(cleaned) <= maxSECEntityNameBytes {
		return cleaned
	}
	end := maxSECEntityNameBytes
	for end > 0 && !utf8.RuneStart(cleaned[end]) {
		end--
	}
	return strings.TrimSpace(cleaned[:end])
}

var (
	revenueTags           = []string{"RevenueFromContractWithCustomerExcludingAssessedTax", "Revenues", "SalesRevenueNet"}
	netIncomeTags         = []string{"NetIncomeLoss"}
	operatingIncomeTags   = []string{"OperatingIncomeLoss"}
	operatingCashFlowTags = []string{"NetCashProvidedByUsedInOperatingActivities", "NetCashProvidedByUsedInOperatingActivitiesContinuingOperations"}
	capexTags             = []string{"PaymentsToAcquirePropertyPlantAndEquipment", "PaymentsToAcquireProductiveAssets"}
	longTermDebtTags      = []string{"LongTermDebtNoncurrent", "LongTermDebt"}
	shortTermDebtTags     = []string{"LongTermDebtCurrent", "DebtCurrent"}
	cashTags              = []string{"CashAndCashEquivalentsAtCarryingValue", "CashCashEquivalentsAndShortTermInvestments"}
	totalAssetsTags       = []string{"Assets"}
	totalEquityTags       = []string{"StockholdersEquity", "StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest"}
	sharesDilutedTags     = []string{"WeightedAverageNumberOfDilutedSharesOutstanding"}
)

type companyFactsPayload struct {
	EntityName string `json:"entityName"`
	Facts      struct {
		USGAAP map[string]struct {
			Units map[string][]xbrlFactRow `json:"units"`
		} `json:"us-gaap"`
	} `json:"facts"`
}

type xbrlFactRow struct {
	FP   string   `json:"fp"`
	Form string   `json:"form"`
	FY   *int     `json:"fy"`
	Val  *float64 `json:"val"`
	End  string   `json:"end"`
}

type annualDatum struct {
	val float64
	end string
}

func isAnnualForm(form string) bool {
	return strings.HasPrefix(form, "10-K") || strings.HasPrefix(form, "20-F")
}

func mergeAnnual(payload *companyFactsPayload, unit string, tags []string) map[int]annualDatum {
	out := make(map[int]annualDatum)
	for _, tag := range tags {
		concept, ok := payload.Facts.USGAAP[tag]
		if !ok {
			continue
		}
		for _, row := range concept.Units[unit] {
			if row.FP != "FY" || !isAnnualForm(row.Form) || row.FY == nil || row.Val == nil {
				continue
			}
			fy := *row.FY
			existing, exists := out[fy]
			if !exists || (row.End != "" && (existing.end == "" || row.End > existing.end)) {
				out[fy] = annualDatum{val: *row.Val, end: row.End}
			}
		}
	}
	return out
}

func optSeriesVal(m map[int]annualDatum, fy int) *float64 {
	d, ok := m[fy]
	if !ok {
		return nil
	}
	v := d.val
	return &v
}

func sumOptional(a, b *float64) *float64 {
	if a == nil && b == nil {
		return nil
	}
	var sum float64
	if a != nil {
		sum += *a
	}
	if b != nil {
		sum += *b
	}
	return &sum
}

// NormalizeCompanyFacts turns raw SEC EDGAR companyfacts JSON into a FundamentalsSnapshot.
func NormalizeCompanyFacts(raw []byte, ticker string, cik string) (*contracts.FundamentalsSnapshot, error) {
	var payload companyFactsPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode SEC EDGAR companyfacts JSON: %w", err)
	}

	revenue := mergeAnnual(&payload, "USD", revenueTags)
	netIncome := mergeAnnual(&payload, "USD", netIncomeTags)
	opIncome := mergeAnnual(&payload, "USD", operatingIncomeTags)
	ocf := mergeAnnual(&payload, "USD", operatingCashFlowTags)
	capex := mergeAnnual(&payload, "USD", capexTags)
	ltDebt := mergeAnnual(&payload, "USD", longTermDebtTags)
	stDebt := mergeAnnual(&payload, "USD", shortTermDebtTags)
	cash := mergeAnnual(&payload, "USD", cashTags)
	assets := mergeAnnual(&payload, "USD", totalAssetsTags)
	equity := mergeAnnual(&payload, "USD", totalEquityTags)
	sharesDiluted := mergeAnnual(&payload, "shares", sharesDilutedTags)

	yearSet := make(map[int]struct{})
	for _, s := range []map[int]annualDatum{
		revenue, netIncome, opIncome, ocf, capex, ltDebt, stDebt, cash, assets, equity, sharesDiluted,
	} {
		for fy := range s {
			yearSet[fy] = struct{}{}
		}
	}

	years := make([]int, 0, len(yearSet))
	for fy := range yearSet {
		years = append(years, fy)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(years)))

	endFor := func(fy int) *string {
		for _, s := range []map[int]annualDatum{revenue, netIncome, ocf, assets} {
			if d, ok := s[fy]; ok && d.end != "" {
				e := d.end
				return &e
			}
		}
		return nil
	}

	periods := make([]contracts.FinancialPeriod, 0, len(years))
	for _, fy := range years {
		ocfVal := optSeriesVal(ocf, fy)
		capexVal := optSeriesVal(capex, fy)
		var fcfVal *float64
		if ocfVal != nil && capexVal != nil {
			v := *ocfVal - *capexVal
			fcfVal = &v
		}
		periods = append(periods, contracts.FinancialPeriod{
			FiscalYear:            fy,
			PeriodType:            contracts.FiscalPeriodAnnual,
			PeriodEnd:             endFor(fy),
			RevenueUSD:            optSeriesVal(revenue, fy),
			NetIncomeUSD:          optSeriesVal(netIncome, fy),
			OperatingIncomeUSD:    optSeriesVal(opIncome, fy),
			OperatingCashFlowUSD:  ocfVal,
			CapitalExpenditureUSD: capexVal,
			FreeCashFlowUSD:       fcfVal,
			TotalDebtUSD:          sumOptional(optSeriesVal(ltDebt, fy), optSeriesVal(stDebt, fy)),
			CashAndEquivalentsUSD: optSeriesVal(cash, fy),
			TotalAssetsUSD:        optSeriesVal(assets, fy),
			TotalEquityUSD:        optSeriesVal(equity, fy),
			SharesDiluted:         optSeriesVal(sharesDiluted, fy),
		})
	}

	var companyName *string
	if name := sanitizeEntityName(payload.EntityName); name != "" {
		companyName = &name
	}
	var cikPtr *string
	if cik != "" {
		c := cik
		cikPtr = &c
	}

	return &contracts.FundamentalsSnapshot{
		Ticker:      strings.ToUpper(strings.TrimSpace(ticker)),
		CompanyName: companyName,
		CIK:         cikPtr,
		Currency:    "USD",
		Periods:     periods,
		Source:      contracts.FundamentalsSourceSECEdgar,
		AsOf:        time.Now().UTC(),
	}, nil
}

// SECEdgarConfig configures an SECEdgarClient.
type SECEdgarConfig struct {
	UserAgent   string
	DataBaseURL string
	WWWBaseURL  string
	HTTPClient  *http.Client
}

type cikEntry struct {
	cik10 string
	title string
}

// SECEdgarClient fetches and normalizes SEC EDGAR fundamentals over HTTPS.
type SECEdgarClient struct {
	userAgent   string
	dataBaseURL string
	wwwBaseURL  string
	httpClient  *http.Client

	mu          sync.RWMutex
	tickerMap   map[string]cikEntry
	tickerGroup flightGroup[map[string]cikEntry]
}

// NewSECEdgarClient constructs an SECEdgarClient with sensible defaults.
func NewSECEdgarClient(cfg SECEdgarConfig) *SECEdgarClient {
	ua := strings.TrimSpace(cfg.UserAgent)
	if ua == "" {
		ua = strings.TrimSpace(os.Getenv("SEC_EDGAR_USER_AGENT"))
	}
	if ua == "" {
		ua = defaultSECUserAgent
		slog.Warn("SEC_EDGAR_USER_AGENT is unset; using placeholder User-Agent for SEC EDGAR requests")
	}
	dataURL := strings.TrimRight(cfg.DataBaseURL, "/")
	if dataURL == "" {
		dataURL = DefaultSECDataBaseURL
	}
	wwwURL := strings.TrimRight(cfg.WWWBaseURL, "/")
	if wwwURL == "" {
		wwwURL = DefaultSECWWWBaseURL
	}
	var hc *http.Client
	if cfg.HTTPClient == nil {
		hc = &http.Client{Timeout: defaultSECTimeout, CheckRedirect: rejectQuoteRedirects}
	} else {
		cp := *cfg.HTTPClient
		if cp.Timeout <= 0 {
			cp.Timeout = defaultSECTimeout
		}
		cp.CheckRedirect = rejectQuoteRedirects
		hc = &cp
	}
	return &SECEdgarClient{
		userAgent:   ua,
		dataBaseURL: dataURL,
		wwwBaseURL:  wwwURL,
		httpClient:  hc,
	}
}

func (c *SECEdgarClient) getBytes(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build SEC EDGAR request for %s: %w", url, err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("SEC EDGAR request failed for %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("SEC EDGAR returned status %d for %s", resp.StatusCode, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSECPayloadBytes))
	if err != nil {
		return nil, fmt.Errorf("read SEC EDGAR response for %s: %w", url, err)
	}
	return data, nil
}

func (c *SECEdgarClient) loadTickerMap(ctx context.Context) (map[string]cikEntry, error) {
	c.mu.RLock()
	if c.tickerMap != nil {
		m := c.tickerMap
		c.mu.RUnlock()
		return m, nil
	}
	c.mu.RUnlock()

	return c.tickerGroup.Do(ctx, companyTickersPath, func(fetchCtx context.Context) (map[string]cikEntry, error) {
		c.mu.RLock()
		if c.tickerMap != nil {
			m := c.tickerMap
			c.mu.RUnlock()
			return m, nil
		}
		c.mu.RUnlock()

		raw, err := c.getBytes(fetchCtx, c.wwwBaseURL+companyTickersPath)
		if err != nil {
			return nil, err
		}
		var decoded map[string]struct {
			CIKStr json.Number `json:"cik_str"`
			Ticker string      `json:"ticker"`
			Title  string      `json:"title"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return nil, fmt.Errorf("decode SEC company_tickers.json: %w", err)
		}

		mapping := make(map[string]cikEntry, len(decoded))
		for _, entry := range decoded {
			cikInt, err := entry.CIKStr.Int64()
			if err != nil || cikInt <= 0 || entry.Ticker == "" {
				continue
			}
			mapping[strings.ToUpper(entry.Ticker)] = cikEntry{
				cik10: fmt.Sprintf("%010d", cikInt),
				title: entry.Title,
			}
		}

		c.mu.Lock()
		c.tickerMap = mapping
		c.mu.Unlock()
		return mapping, nil
	})
}

// ResolveCIK resolves a ticker symbol to its 10-digit zero-padded CIK and company title.
func (c *SECEdgarClient) ResolveCIK(ctx context.Context, ticker string) (string, string, error) {
	mapping, err := c.loadTickerMap(ctx)
	if err != nil {
		return "", "", err
	}
	hit, ok := mapping[strings.ToUpper(strings.TrimSpace(ticker))]
	if !ok {
		return "", "", fmt.Errorf("no SEC CIK found for ticker %q", formatSafeTicker(ticker))
	}
	return hit.cik10, hit.title, nil
}

// GetFundamentals fetches and normalizes annual fundamentals for ticker from SEC EDGAR.
func (c *SECEdgarClient) GetFundamentals(ctx context.Context, ticker string) (*contracts.FundamentalsSnapshot, error) {
	cik10, _, err := c.ResolveCIK(ctx, ticker)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s/api/xbrl/companyfacts/CIK%s.json", c.dataBaseURL, cik10)
	raw, err := c.getBytes(ctx, url)
	if err != nil {
		return nil, err
	}
	return NormalizeCompanyFacts(raw, ticker, cik10)
}
