package server

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/konglong87/super-niuma/internal/config"
	"github.com/konglong87/super-niuma/internal/super/websearch"
	"github.com/konglong87/super-niuma/internal/tools"
)

// Neutral probes: a test never sends anything of the user's.
const (
	webSearchTestQuery = "人工智能 最新进展"
	webSearchTestPage  = "https://example.com/"
)

// WebSearchServicesResponse is the payload of GET /runtime/web-search.
type WebSearchServicesResponse struct {
	Services []websearch.Provider `json:"services"`
	// Default answers while no service is enabled.
	Default string `json:"default"`
}

type WebSearchTestRequest struct {
	Doc      map[string]any `json:"doc"`
	Provider string         `json:"provider"`
	Action   string         `json:"action" enums:"search,read"`
}

type WebSearchTestResponse struct {
	OK bool `json:"ok"`
	// Reason is empty on success.
	Reason    string `json:"reason,omitempty" enums:"key_invalid,quota_or_rate_limit,network,blocked_by_sandbox,not_configured,no_results,service_error"`
	LatencyMS int64  `json:"latency_ms"`
	// Count is the number of search results; 0 for a page read.
	Count int `json:"count"`
}

func registerWebSearchRoutes(router *gin.Engine, opts Options) {
	router.GET("/runtime/web-search", webSearchServicesGin(opts))
	router.POST("/runtime/web-search/test", webSearchTestGin(opts))
}

func webSearchServicesGin(opts Options) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !authorize(c.Writer, c.Request, opts.AuthToken) {
			return
		}
		writeJSON(c.Writer, WebSearchServicesResponse{Services: websearch.Catalog(), Default: websearch.DefaultProvider})
	}
}

func webSearchTestGin(opts Options) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !authorize(c.Writer, c.Request, opts.AuthToken) {
			return
		}
		var input WebSearchTestRequest
		if err := json.NewDecoder(io.LimitReader(c.Request.Body, 10<<20)).Decode(&input); err != nil || input.Doc == nil {
			http.Error(c.Writer, "request requires a settings doc object", http.StatusBadRequest)
			return
		}
		service, ok := websearch.Lookup(input.Provider)
		if !ok || (input.Action != "search" && input.Action != "read") || (input.Action == "read" && !service.CanRead) {
			http.Error(c.Writer, "unknown search service or action", http.StatusBadRequest)
			return
		}
		// Only the web search part matters here, so an unrelated unfinished edit
		// elsewhere in the draft cannot fail the test.
		draft := map[string]any{"webSearch": input.Doc["webSearch"]}
		globalSettingsMu.Lock()
		stored, err := readStoredSettingsDocument()
		globalSettingsMu.Unlock()
		if err == nil {
			err = restoreSecrets(draft, stored)
		}
		if err != nil {
			http.Error(c.Writer, err.Error(), http.StatusBadRequest)
			return
		}
		data, _ := json.Marshal(draft)
		var settings config.Settings
		if json.Unmarshal(data, &settings) != nil {
			http.Error(c.Writer, "invalid web search settings", http.StatusBadRequest)
			return
		}

		client := websearch.New(settings.WebSearch)
		var resp WebSearchTestResponse
		start := time.Now()
		if input.Action == "read" {
			_, err = client.ReadWith(c.Request.Context(), service.Slug, webSearchTestPage, tools.SandboxConfig{})
		} else {
			var results []websearch.Result
			results, err = client.SearchWith(c.Request.Context(), service.Slug, webSearchTestQuery, tools.SandboxConfig{})
			resp.Count = len(results)
			if err == nil && resp.Count == 0 {
				err = &websearch.Error{Reason: websearch.ReasonNoResults}
			}
		}
		resp.LatencyMS = time.Since(start).Milliseconds()
		if err != nil {
			resp.Reason = string(websearch.ReasonOf(err))
		}
		resp.OK = err == nil
		c.Header("Cache-Control", "no-store")
		writeJSON(c.Writer, resp)
	}
}
