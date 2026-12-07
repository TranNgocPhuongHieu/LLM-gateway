package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const KiroQuotaURL = "https://kiro.pix4k.com/api/pub/quota"

type KiroQuotaCredential struct {
	Label  string
	APIKey string
}

type KiroQuotaKeyResult struct {
	Label           string  `json:"label"`
	Name            string  `json:"name,omitempty"`
	UsedCredits     float64 `json:"used_credits"`
	LimitCredits    float64 `json:"limit_credits"`
	Remaining       float64 `json:"remaining_credits"`
	UsedPercent     float64 `json:"used_percent"`
	Unlimited       bool    `json:"unlimited"`
	Status          string  `json:"status"`
	Error           string  `json:"error,omitempty"`
	QuotaMode       string  `json:"quota_mode,omitempty"`
	UsedTokens      float64 `json:"used_tokens,omitempty"`
	LimitTokens     float64 `json:"limit_tokens,omitempty"`
	RemainingTokens float64 `json:"remaining_tokens,omitempty"`
}

type KiroQuotaReport struct {
	Keys           []KiroQuotaKeyResult `json:"keys"`
	TotalRemaining float64              `json:"total_remaining"`
	TotalLimit     float64              `json:"total_limit"`
	TotalUsed      float64              `json:"total_used"`
}

// kiroRelayHosts are the hosts a Kiro channel may relay through. Quota checks
// always use KiroQuotaURL on the original host, whichever relay host is set.
var kiroRelayHosts = []string{"kiro.pix4k.com", "gateway.pix4k.com"}

func IsKiroBaseURL(baseURL string) bool {
	baseURL = strings.ToLower(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	for _, host := range kiroRelayHosts {
		for _, scheme := range []string{"https://", "http://"} {
			origin := scheme + host
			if baseURL == origin || strings.HasPrefix(baseURL, origin+"/") {
				return true
			}
		}
	}
	return false
}

// kiroQuotaWorkers bounds concurrent calls to the Kiro quota API. Kiro takes
// 2-4 s per key, so checking keys one by one made the page wait for the sum.
const kiroQuotaWorkers = 4

var kiroQuotaURL = KiroQuotaURL

func CheckKiroQuotas(ctx context.Context, credentials []KiroQuotaCredential) KiroQuotaReport {
	report := KiroQuotaReport{Keys: make([]KiroQuotaKeyResult, len(credentials))}
	client := &http.Client{Timeout: 10 * time.Second}
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(kiroQuotaWorkers, len(credentials)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				report.Keys[index] = checkKiroQuota(ctx, client, credentials[index])
			}
		}()
	}
	for index := range credentials {
		jobs <- index
	}
	close(jobs)
	workers.Wait()

	for _, row := range report.Keys {
		if row.Status == "ok" && row.QuotaMode != "token" {
			report.TotalUsed += row.UsedCredits
			if !row.Unlimited {
				report.TotalLimit += row.LimitCredits
				report.TotalRemaining += row.Remaining
			}
		}
	}
	return report
}

func checkKiroQuota(ctx context.Context, client *http.Client, credential KiroQuotaCredential) KiroQuotaKeyResult {
	row := KiroQuotaKeyResult{Label: credential.Label, Status: "error"}
	apiKey := strings.TrimSpace(credential.APIKey)
	if apiKey == "" {
		row.Error = "Missing Kiro key"
		return row
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, kiroQuotaURL, nil)
	if err != nil {
		row.Error = err.Error()
		return row
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		row.Error = err.Error()
		return row
	}
	defer resp.Body.Close()
	var response map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		row.Error = err.Error()
		return row
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		row.Error = fmt.Sprintf("Kiro returned HTTP %d", resp.StatusCode)
		return row
	}
	return parseKiroQuotaResult(credential.Label, response)
}

func parseKiroQuotaResult(label string, response map[string]any) KiroQuotaKeyResult {
	for _, key := range []string{"data", "quota"} {
		if nested, ok := response[key].(map[string]any); ok {
			response = nested
			break
		}
	}
	row := KiroQuotaKeyResult{Label: label, Status: "ok"}
	row.QuotaMode = strings.ToLower(kiroString(response, "quota_mode", "mode"))
	row.UsedTokens = kiroNumber(response, "token_used", "tokens_used")
	row.LimitTokens = kiroNumber(response, "token_limit", "tokens_limit")
	row.RemainingTokens = kiroNumber(response, "remaining_tokens", "tokens_remaining")
	row.Name = kiroString(response, "name", "key_name")
	if row.QuotaMode == "token" {
		limit, hasLimit := response["token_limit"].(float64)
		used, hasUsed := response["token_used"].(float64)
		remaining, hasRemaining := response["remaining"].(float64)
		if !hasLimit || !hasUsed || !hasRemaining || limit < 0 || used < 0 || remaining < 0 {
			row.Status = "error"
			row.Error = "Invalid Kiro token quota response"
			return row
		}
		row.LimitTokens, row.UsedTokens, row.RemainingTokens = limit, used, remaining
		row.Unlimited = limit == 0
		if limit > 0 {
			row.UsedPercent = used / limit * 100
		}
		return row
	}
	row.UsedCredits = kiroNumber(response, "used_credits", "credits_used", "credit_used", "used")
	row.LimitCredits = kiroNumber(response, "limit_credits", "credit_limit", "limit")
	row.Remaining = kiroNumber(response, "remaining_credits", "credits_remaining", "remaining", "credits")
	row.Unlimited = row.LimitCredits <= 0
	if row.LimitCredits > 0 {
		if row.UsedCredits == 0 && row.Remaining > 0 {
			row.UsedCredits = max(0, row.LimitCredits-row.Remaining)
		}
		if row.Remaining == 0 && row.UsedCredits > 0 {
			row.Remaining = max(0, row.LimitCredits-row.UsedCredits)
		}
		row.UsedPercent = row.UsedCredits / row.LimitCredits * 100
	} else {
		row.Unlimited = true
	}
	return row
}

func kiroNumber(values map[string]any, keys ...string) float64 {
	for _, key := range keys {
		if value, ok := values[key].(float64); ok {
			return value
		}
	}
	return 0
}

func kiroString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key].(string); ok {
			return value
		}
	}
	return ""
}
