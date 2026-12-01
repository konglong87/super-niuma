package channelbridge

import (
	"context"
	"testing"

	ch "github.com/konglong87/super-niuma/internal/channel"
	"github.com/konglong87/super-niuma/internal/super/router"
)

const selfID = "ou_self"

var (
	selfKey   = ch.Mention{Key: "@_user_1", ExternalID: selfID, Name: "Team Bot", IsBot: true}
	otherUser = ch.Mention{Key: "@_user_2", ExternalID: "ou_other", Name: "Coder"}
	otherBot  = ch.Mention{Key: "@_user_3", ExternalID: "ou_other_bot", Name: "Other Bot", IsBot: true}
)

func TestWithoutSelfMentions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		text     string
		mentions []ch.Mention
		want     string
	}{
		{"self key then free text", "@_user_1 fix the login bug", []ch.Mention{selfKey}, "fix the login bug"},
		{"self key then handle", "@_user_1 @coder 修复登录问题", []ch.Mention{selfKey}, "@coder 修复登录问题"},
		{"self key then run", "@_user_1  /run safe", []ch.Mention{selfKey}, "/run safe"},
		{"rich text display name", "@Team Bot fix the login bug", []ch.Mention{selfKey}, "fix the login bug"},
		{"only self", "@_user_1", []ch.Mention{selfKey}, ""},
		{"only handle", "@coder", nil, "@coder"},
		{"handle in group with self later", "@coder please @_user_1", []ch.Mention{selfKey}, "@coder please @_user_1"},
		{"direct message without mention", "fix the login bug", nil, "fix the login bug"},
		{"leading space kept when nothing removed", "  fix it", nil, "  fix it"},
		{"another user leads", "@_user_2 @_user_1 fix it", []ch.Mention{otherUser, selfKey}, "@_user_2 @_user_1 fix it"},
		{"another bot is not this bot", "@_user_3 fix it", []ch.Mention{otherBot}, "@_user_3 fix it"},
		{"key boundary", "@_user_10 fix it", []ch.Mention{selfKey}, "@_user_10 fix it"},
		{"name boundary", "@Team Botany fix it", []ch.Mention{selfKey}, "@Team Botany fix it"},
		{"each proven mention once", "@Coder @Coder fix it", []ch.Mention{{Key: "@_user_1", ExternalID: selfID, Name: "Coder"}}, "@Coder fix it"},
		{"two proven mentions", "@_user_1 @_user_4 fix it", []ch.Mention{selfKey, {Key: "@_user_4", ExternalID: selfID}}, "fix it"},
		{"bot id form", "@ou_self fix it", []ch.Mention{{Key: "@_user_1", ExternalID: selfID}}, "fix it"},
		{"unproven name is kept", "@Team Bot fix it", []ch.Mention{{Key: "@_user_1", ExternalID: "ou_someone", Name: "Team Bot", IsBot: true}}, "@Team Bot fix it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := withoutSelfMentions(tc.text, tc.mentions, selfID); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	if got := withoutSelfMentions("@_user_1 fix it", []ch.Mention{{Key: "@_user_1"}}, ""); got != "@_user_1 fix it" {
		t.Fatalf("unknown bot identity stripped %q", got)
	}
}

func TestFeishuEnvelopeDropsOnlyTheBotsOwnLeadingMention(t *testing.T) {
	var got []string
	a := &fakeAdapter{bot: selfID, resolved: ch.ThreadResolution{Source: ch.ThreadSourceRawMessageLookup}}
	feishuBridge(t, a, handleFunc(func(_ context.Context, e router.Envelope) (router.Decision, error) {
		got = append(got, e.Text)
		return router.Decision{Action: router.ActionClarification, Code: router.CodeClarification}, nil
	}))
	for _, tc := range []struct {
		text     string
		chat     ch.ChatType
		mentions []ch.Mention
		bot      bool
		want     string
	}{
		{"@_user_1 fix the login bug", ch.ChatTypeGroup, []ch.Mention{selfKey}, true, "fix the login bug"},
		{"@_user_1 @coder 修复登录问题", ch.ChatTypeGroup, []ch.Mention{selfKey}, true, "@coder 修复登录问题"},
		{"@_user_1 /run safe", ch.ChatTypeGroup, []ch.Mention{selfKey}, true, "/run safe"},
		{"@coder", ch.ChatTypeP2P, nil, false, "@coder"},
		{"fix the login bug", ch.ChatTypeP2P, nil, false, "fix the login bug"},
	} {
		m := incoming()
		m.Text, m.ChatType, m.Mentions, m.MentionedBot = tc.text, tc.chat, tc.mentions, tc.bot
		if d := a.inbound(context.Background(), m); !d.Ack {
			t.Fatalf("%q not accepted: %+v", tc.text, d)
		}
		if got[len(got)-1] != tc.want {
			t.Fatalf("%q reached the router as %q, want %q", tc.text, got[len(got)-1], tc.want)
		}
	}
}
