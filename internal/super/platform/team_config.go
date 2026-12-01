package platform

import (
	"strings"
	"time"
	_ "time/tzdata" // zone names must resolve on machines without a zone database
	"unicode"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/dispatch"
	"github.com/konglong87/super-niuma/internal/super/task"
)

const (
	maxTeamRules      = bot.MaxBotsPerScope
	maxRuleKeywords   = 32
	maxKeywordBytes   = 64
	maxClassifierName = task.MaxModelBytes
	maxTimezoneBytes  = 64
	maxDailyTokens    = 1 << 40
)

// TeamConfig is the optional bot-team section of platform.json. Bots live in
// the database; this section only says how a task is dispatched among them.
// Without it the team is off and chat free text keeps asking for clarification.
type TeamConfig struct {
	// Rules are checked in order; the first keyword hit picks its bot.
	Rules []TeamRule `json:"rules,omitempty"`
	// DefaultHandle takes a task no rule or classifier could place.
	DefaultHandle string `json:"default_handle,omitempty"`
	// Classifier is the model that breaks ties. Absent or with an empty model,
	// no model is ever asked.
	Classifier *TeamClassifier `json:"classifier,omitempty"`
	// Timezone is the IANA zone name (for example "Asia/Shanghai") routine
	// schedules are read in. Empty means the machine's local zone.
	Timezone string `json:"timezone,omitempty"`
}

// location is the zone routine schedules are read in.
func (c TeamConfig) location() (*time.Location, error) {
	if c.Timezone == "" {
		return time.Local, nil
	}
	return time.LoadLocation(c.Timezone)
}

type TeamRule struct {
	Handle   string   `json:"handle"`
	Keywords []string `json:"keywords"`
}

// TeamClassifier names the model route used to classify free text. An empty
// provider uses the selected route for the model.
type TeamClassifier struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// DailyTokens caps the tokens the classifier may use per scope and UTC
	// day, counting what each request reserves until its real usage is known.
	// 0 or absent means no cap.
	DailyTokens int `json:"daily_tokens,omitempty"`
}

func (c TeamConfig) rules() []dispatch.Rule {
	out := make([]dispatch.Rule, len(c.Rules))
	for i, r := range c.Rules {
		out[i] = dispatch.Rule{Handle: r.Handle, Keywords: append([]string(nil), r.Keywords...)}
	}
	return out
}

// usesModel reports whether a classifier model is configured.
func (c TeamConfig) usesModel() bool { return c.Classifier != nil && c.Classifier.Model != "" }

func validateTeam(t *TeamConfig) error {
	if t == nil {
		return nil
	}
	if t.Timezone != "" {
		if len(t.Timezone) > maxTimezoneBytes || t.Timezone == "Local" || !plainText(t.Timezone, maxTimezoneBytes) {
			return control.ErrInvalid
		}
		if _, err := time.LoadLocation(t.Timezone); err != nil {
			return control.ErrInvalid
		}
	}
	if len(t.Rules) > maxTeamRules || (t.DefaultHandle != "" && !bot.ValidHandle(t.DefaultHandle)) {
		return control.ErrInvalid
	}
	for _, r := range t.Rules {
		if !bot.ValidHandle(r.Handle) || len(r.Keywords) == 0 || len(r.Keywords) > maxRuleKeywords {
			return control.ErrInvalid
		}
		for _, k := range r.Keywords {
			if strings.TrimSpace(k) == "" || !plainText(k, maxKeywordBytes) {
				return control.ErrInvalid
			}
		}
	}
	if c := t.Classifier; c != nil {
		if (c.Provider != "" && !control.ValidID(c.Provider)) || (c.Model == "" && c.Provider != "") || !plainText(c.Model, maxClassifierName) {
			return control.ErrInvalid
		}
		if c.DailyTokens < 0 || c.DailyTokens > maxDailyTokens || (c.DailyTokens > 0 && c.Model == "") {
			return control.ErrInvalid
		}
	}
	return nil
}

// plainText is valid UTF-8 of at most max bytes without control characters.
func plainText(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}
