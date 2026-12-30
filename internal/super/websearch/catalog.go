// Package websearch holds the built-in web search services a user can pick on
// the Desktop "Web search" settings page: their catalog, one small adapter per
// service, and the chain that moves on to the next enabled service when one is
// rate limited, slow or down. Page reading (WebFetch) can use the same services.
package websearch

import (
	"net/url"
	"strings"

	"github.com/konglong87/super-niuma/internal/config"
)

// Key says whether a service needs an API key.
type Key string

const (
	KeyNone     Key = "none"     // there is no key
	KeyOptional Key = "optional" // officially works without one, with lower limits
	KeyRequired Key = "required"
)

// DefaultProvider answers when the user has enabled nothing. It needs no key,
// is reachable from mainland China and is not a third-party search API.
const DefaultProvider = "bing-cn"

// Provider is one card on the settings page. It never carries a credential.
type Provider struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	NameEN        string `json:"name_en"`
	Description   string `json:"description"`
	DescriptionEN string `json:"description_en"`
	Key           Key    `json:"key" enums:"none,optional,required"`
	// NeedsURL marks a self-hosted service: the user supplies its address.
	NeedsURL bool `json:"needs_url"`
	// CanRead marks a service that also returns the text of a page.
	CanRead bool `json:"can_read"`
	// SignupURL is the official page where a key is created.
	SignupURL string `json:"signup_url,omitempty"`
}

var catalog = []Provider{
	{Slug: DefaultProvider, Name: "必应中国", NameEN: "Bing China", Key: KeyNone,
		Description:   "国内可直连。读取搜索结果页，不是搜索接口，偶尔不够准。",
		DescriptionEN: "Reachable from mainland China. Reads the results page rather than an API, so relevance varies."},
	{Slug: "exa", Name: "Exa", NameEN: "Exa", Key: KeyOptional, CanRead: true, SignupURL: "https://dashboard.exa.ai/api-keys",
		Description:   "语义搜索，适合用一句话描述想找的内容。",
		DescriptionEN: "Semantic search; works best when you describe the page you want."},
	{Slug: "anysearch", Name: "AnySearch", NameEN: "AnySearch", Key: KeyOptional, CanRead: true, SignupURL: "https://anysearch.com/console/api-keys",
		Description:   "通用搜索，中英文都可以，结果带发布日期。",
		DescriptionEN: "General search in Chinese and English, with publish dates."},
	{Slug: "parallel", Name: "Parallel", NameEN: "Parallel", Key: KeyOptional, CanRead: true, SignupURL: "https://platform.parallel.ai",
		Description:   "面向 Agent 的搜索，摘录较完整。免费额度较少。",
		DescriptionEN: "Search built for agents, with fuller excerpts. The free allowance is small."},
	{Slug: "keenable", Name: "Keenable", NameEN: "Keenable", Key: KeyOptional, CanRead: true, SignupURL: "https://keenable.ai",
		Description:   "独立网页索引，结果带摘要。",
		DescriptionEN: "An independent web index that returns snippets."},
	{Slug: "firecrawl", Name: "Firecrawl", NameEN: "Firecrawl", Key: KeyOptional, CanRead: true, SignupURL: "https://www.firecrawl.dev/app/api-keys",
		Description:   "擅长读取要运行脚本才显示内容的网页。",
		DescriptionEN: "Good at reading pages that only render with scripts."},
	{Slug: "tavily", Name: "Tavily", NameEN: "Tavily", Key: KeyOptional, CanRead: true, SignupURL: "https://app.tavily.com",
		Description:   "为 Agent 设计的搜索。共用网络时免密钥容易限流。",
		DescriptionEN: "Search designed for agents. Without a key, shared networks are often rate limited."},
	{Slug: "bocha", Name: "博查", NameEN: "Bocha", Key: KeyRequired, SignupURL: "https://open.bocha.cn",
		Description:   "国内的中文搜索接口，返回网页摘要。",
		DescriptionEN: "A Chinese search API that returns page summaries."},
	{Slug: "zhipu", Name: "智谱搜索", NameEN: "Zhipu search", Key: KeyRequired, SignupURL: "https://bigmodel.cn/usercenter/proj-mgmt/apikeys",
		Description:   "智谱开放平台的搜索接口，与 GLM 模型共用 Key。",
		DescriptionEN: "Search from the Zhipu open platform; uses the same key as GLM models."},
	{Slug: "searxng", Name: "SearXNG", NameEN: "SearXNG", Key: KeyNone, NeedsURL: true,
		Description:   "自己部署的聚合搜索。实例需要开启 JSON 格式。",
		DescriptionEN: "Your own metasearch instance. Its JSON format must be enabled."},
}

// Catalog returns the built-in services in display order.
func Catalog() []Provider { return append([]Provider(nil), catalog...) }

// Lookup finds a service by slug.
func Lookup(slug string) (Provider, bool) {
	for _, p := range catalog {
		if p.Slug == slug {
			return p, true
		}
	}
	return Provider{}, false
}

// SignupHosts returns the host of every signup_url, so the Desktop "open
// external link" bridge can allow exactly those.
func SignupHosts() []string {
	var hosts []string
	for _, p := range catalog {
		if u, err := url.Parse(p.SignupURL); err == nil && u.Hostname() != "" {
			hosts = append(hosts, strings.ToLower(u.Hostname()))
		}
	}
	return hosts
}

// Order returns the services to try, in order: the enabled ones that are
// usable, or the default when there are none.
func Order(settings *config.WebSearchSettings) []string {
	var order []string
	if settings != nil {
		seen := map[string]bool{}
		for _, slug := range settings.Order {
			p, ok := Lookup(slug)
			if !ok || seen[slug] || !configured(p, settings.Providers[slug]) {
				continue
			}
			seen[slug] = true
			order = append(order, slug)
		}
	}
	if len(order) == 0 {
		return []string{DefaultProvider}
	}
	return order
}

func configured(p Provider, account config.WebSearchProviderSettings) bool {
	if p.Key == KeyRequired && strings.TrimSpace(account.APIKey) == "" {
		return false
	}
	return !p.NeedsURL || strings.TrimSpace(account.BaseURL) != ""
}

// CustomEndpoint returns the older webSearch.endpoint setting when it is still
// in charge: nothing is enabled and it points somewhere other than Bing China,
// which has a proper adapter.
func CustomEndpoint(settings *config.WebSearchSettings) string {
	if settings == nil || len(settings.Order) > 0 {
		return ""
	}
	endpoint := strings.TrimSpace(settings.Endpoint)
	if u, err := url.Parse(endpoint); err == nil && strings.EqualFold(u.Hostname(), "cn.bing.com") {
		return ""
	}
	return endpoint
}
