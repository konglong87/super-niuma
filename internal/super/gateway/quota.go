package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Quota is what a provider's own API says about a key's allowance. Only
// providers with an official key endpoint are asked; today that is
// OpenRouter (GET /api/v1/key).
type Quota struct {
	Route          string   `json:"route"`
	Provider       string   `json:"provider"`
	Label          string   `json:"label,omitempty"`
	FreeTier       *bool    `json:"free_tier,omitempty"`
	Usage          *float64 `json:"usage,omitempty"`
	Limit          *float64 `json:"limit,omitempty"`
	LimitRemaining *float64 `json:"limit_remaining,omitempty"`
	// FreeDailyLimit is OpenRouter's daily allowance for :free models: 50
	// requests on the free tier, 1,000 once 10 credits were bought. The key
	// endpoint reports it, with the day's use across every client of the key.
	FreeDailyLimit int  `json:"free_daily_limit,omitempty"`
	FreeUsed       *int `json:"free_used,omitempty"`
	// UsedToday counts today's requests this route answered through the
	// gateway; the agent's own calls and other clients are not included.
	UsedToday int    `json:"used_today"`
	Error     string `json:"error,omitempty"`
}

// Quotas asks each supported provider once per key.
func Quotas(ctx context.Context, client *http.Client, routes []Route, today []Decision) []Quota {
	used := map[string]int{}
	for _, d := range today {
		if !failed(d) {
			used[d.Route]++
		}
	}
	seen := map[string]bool{}
	out := []Quota{}
	for _, r := range routes {
		if hostOf(r.BaseURL) != "openrouter.ai" || r.apiKey == "" || seen[r.apiKey] {
			continue
		}
		seen[r.apiKey] = true
		q := openRouterQuota(ctx, client, r)
		q.UsedToday = used[r.Name]
		out = append(out, q)
	}
	return out
}

func openRouterQuota(ctx context.Context, client *http.Client, r Route) Quota {
	q := Quota{Route: r.Name, Provider: "OpenRouter"}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(r.BaseURL, "/")+"/key", nil)
	if err != nil {
		q.Error = err.Error()
		return q
	}
	req.Header.Set("Authorization", "Bearer "+r.apiKey)
	resp, err := client.Do(req)
	if err != nil {
		q.Error = "network: " + shortError(err)
		return q
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		q.Error = fmt.Sprintf("OpenRouter answered %d", resp.StatusCode)
		return q
	}
	var body struct {
		Data struct {
			Label          string   `json:"label"`
			Usage          *float64 `json:"usage"`
			Limit          *float64 `json:"limit"`
			LimitRemaining *float64 `json:"limit_remaining"`
			IsFreeTier     *bool    `json:"is_free_tier"`
			FreeDaily      *struct {
				Used  int `json:"used"`
				Limit int `json:"limit"`
			} `json:"free_model_daily_requests"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		q.Error = "unreadable answer from OpenRouter"
		return q
	}
	d := body.Data
	q.Label, q.Usage, q.Limit, q.LimitRemaining, q.FreeTier = d.Label, d.Usage, d.Limit, d.LimitRemaining, d.IsFreeTier
	switch {
	case d.FreeDaily != nil && d.FreeDaily.Limit > 0:
		used := d.FreeDaily.Used
		q.FreeDailyLimit, q.FreeUsed = d.FreeDaily.Limit, &used
	case d.IsFreeTier != nil:
		q.FreeDailyLimit = 1000
		if *d.IsFreeTier {
			q.FreeDailyLimit = 50
		}
	}
	return q
}
