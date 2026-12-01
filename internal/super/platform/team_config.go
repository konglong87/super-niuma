package platform

import (
	"strings"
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
	}
	return nil
}

// plainText is valid UTF-8 of at most max bytes without control characters.
func plainText(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}
