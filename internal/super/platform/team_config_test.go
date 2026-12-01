package platform

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestConfigWithoutTeamStillLoads(t *testing.T) {
	c, err := decodeConfig([]byte(exampleConfig()))
	if err != nil || c.Team != nil {
		t.Fatalf("old configuration: team=%v err=%v", c.Team, err)
	}
	out, _ := json.Marshal(c)
	if strings.Contains(string(out), `"team"`) {
		t.Fatal("an absent team section is written back")
	}
}

func withTeam(t *testing.T, team string) error {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(exampleConfig()), &m); err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal([]byte(team), &v); err != nil {
		t.Fatal(err)
	}
	m["team"] = v
	data, _ := json.Marshal(m)
	_, err := decodeConfig(data)
	return err
}

func TestConfigTeamSection(t *testing.T) {
	good := []string{
		`{}`,
		`{"rules":[{"handle":"coder","keywords":["bug","修复"]}],"default_handle":"coder"}`,
		`{"classifier":{"model":"small-model"}}`,
		`{"classifier":{"provider":"route-a","model":"small-model"}}`,
		`{"classifier":{}}`,
		`{"classifier":{"model":"small-model","daily_tokens":0}}`,
		`{"classifier":{"model":"small-model","daily_tokens":50000}}`,
		`{"classifier":{"provider":"route-a","model":"small-model","daily_tokens":1}}`,
		`{"timezone":"Asia/Shanghai"}`,
		`{"timezone":"UTC"}`,
		`{"timezone":""}`,
	}
	for _, g := range good {
		if err := withTeam(t, g); err != nil {
			t.Errorf("%s: %v", g, err)
		}
	}
	bad := []string{
		`{"rules":[{"handle":"Coder","keywords":["bug"]}]}`,
		`{"rules":[{"handle":"coder","keywords":[]}]}`,
		`{"rules":[{"handle":"coder","keywords":["  "]}]}`,
		`{"rules":[{"handle":"coder","keywords":["a\u0007b"]}]}`,
		`{"rules":[{"handle":"coder","keywords":["` + strings.Repeat("k", maxKeywordBytes+1) + `"]}]}`,
		`{"default_handle":"x"}`,
		`{"classifier":{"provider":"route-a"}}`,
		`{"classifier":{"provider":"bad route","model":"m"}}`,
		`{"classifier":{"model":"` + strings.Repeat("m", maxClassifierName+1) + `"}}`,
		`{"classifier":{"model":"m","daily_tokens":-1}}`,
		`{"classifier":{"model":"m","daily_tokens":1.5}}`,
		`{"classifier":{"model":"m","daily_tokens":"100"}}`,
		`{"classifier":{"model":"m","daily_tokens":1099511627777}}`,
		`{"classifier":{"daily_tokens":100}}`,
		`{"unknown":true}`,
		`{"rules":[{"handle":"coder","keywords":["bug"],"extra":1}]}`,
		`{"timezone":"Mars/Olympus"}`,
		`{"timezone":"Local"}`,
		`{"timezone":"../etc/localtime"}`,
		`{"timezone":"` + strings.Repeat("Z", maxTimezoneBytes+1) + `"}`,
	}
	for _, b := range bad {
		if err := withTeam(t, b); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
	var rules []string
	for i := 0; i <= maxTeamRules; i++ {
		rules = append(rules, `{"handle":"coder","keywords":["bug"]}`)
	}
	if err := withTeam(t, `{"rules":[`+strings.Join(rules, ",")+`]}`); err == nil {
		t.Error("too many rules accepted")
	}
}

func TestTeamTimezoneDefaultsToTheLocalZone(t *testing.T) {
	if loc, err := (TeamConfig{}).location(); err != nil || loc != time.Local {
		t.Fatalf("%v %v", loc, err)
	}
	loc, err := (TeamConfig{Timezone: "Asia/Shanghai"}).location()
	if err != nil || loc.String() != "Asia/Shanghai" {
		t.Fatalf("%v %v", loc, err)
	}
}
