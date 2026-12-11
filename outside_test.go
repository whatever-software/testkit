package testkit

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// A Discord webhook is answered and kept, the way Discord answers it — 204,
// no body — and the rest of discord.com is still an unexpected host, like
// any other.
func TestOutsideAnswersDiscordWebhooksOnly(t *testing.T) {
	o := NewOutside()
	c := o.Client()
	resp, err := c.Post("https://discord.com/api/webhooks/123/abc", "application/json",
		strings.NewReader(`{"content":"**Hello:** there","allowed_mentions":{"parse":[]}}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("status %d, want 204", resp.StatusCode)
	}
	got := o.DiscordMessages()
	if len(got) != 1 || got[0].Content != "**Hello:** there" || got[0].Webhook != "/api/webhooks/123/abc" {
		t.Fatalf("kept: %+v", got)
	}
	if p, ok := got[0].AllowedMentions["parse"].([]any); !ok || len(p) != 0 {
		t.Fatalf("allowed_mentions: %+v", got[0].AllowedMentions)
	}
	if _, err := c.Post("https://discord.com/api/v10/channels/1/messages", "application/json", strings.NewReader(`{}`)); err == nil {
		t.Fatal("a non-webhook discord.com call was answered")
	}
	if _, err := c.Get("https://example.com/"); err == nil {
		t.Fatal("an unknown host was answered")
	}
	if len(o.SlackMessages()) != 0 {
		t.Fatal("a Discord post was kept as Slack")
	}
}

// Slack and Resend are answered and kept; a host taught with Handle wins over
// the built-ins; Sent counts everything.
func TestOutsideKeepsSlackAndResend(t *testing.T) {
	o := NewOutside()
	c := o.Client()
	res, err := c.Post("https://slack.com/api/chat.postMessage", "application/json", strings.NewReader(`{"channel":"C0TEST","text":"hi"}`))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("slack: %v %v", res, err)
	}
	res, err = c.Post("https://api.resend.com/emails", "application/json",
		strings.NewReader(`{"from":"a@example.com","to":["b@example.test"],"subject":"Hi","attachments":[{"filename":"x.png","content_id":"x"}]}`))
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("resend: %v %v", res, err)
	}
	if m := o.SlackMessages(); len(m) != 1 || m[0]["text"] != "hi" {
		t.Fatalf("slack kept %v", m)
	}
	if m := o.Mails(); len(m) != 1 || m[0].Subject != "Hi" || m[0].To[0] != "b@example.test" || m[0].Attachments[0].ContentID != "x" {
		t.Fatalf("mails kept %+v", m)
	}
	o.Handle("api.resend.com", func(*http.Request, []byte) (int, string) { return 500, `{"message":"down"}` })
	res, err = c.Post("https://api.resend.com/emails", "application/json", strings.NewReader(`{}`))
	if err != nil || res.StatusCode != 500 || len(o.Mails()) != 1 {
		t.Fatalf("handled: %v %v", res, err)
	}
	if o.Sent() != 3 {
		t.Fatalf("sent %d", o.Sent())
	}
}

// The bot API, once asked: a post kept and answered with an id, a channel
// read, a hidden channel, a refused post, and no "Bot " authorization a 401.
func TestOutsideAnswersDiscordsBotAPIOnceAsked(t *testing.T) {
	o := NewOutside()
	c := o.Client()
	call := func(method, path, body string, bot bool) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, "https://discord.com/api/v10/channels/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if bot {
			req.Header.Set("Authorization", "Bot test")
		}
		res, err := c.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, _ := call("POST", "1/messages", `{}`, true); code != 0 {
		t.Fatalf("the bot API answered before DiscordBot: %d", code)
	}
	o.DiscordBot()
	if code, _ := call("POST", "1/messages", `{}`, false); code != 401 {
		t.Fatalf("no authorization: %d", code)
	}
	code, body := call("POST", "1/messages", `{"content":"hello","message_reference":{"message_id":"7"}}`, true)
	if code != 200 || !strings.Contains(body, `"channel_id":"1"`) {
		t.Fatalf("post: %d %s", code, body)
	}
	if p := o.BotPosts(); len(p) != 1 || p[0].Content != "hello" || p[0].Channel != "1" || p[0].Reference["message_id"] != "7" {
		t.Fatalf("kept %+v", p)
	}
	o.SetChannel("2", `{"id":"2","type":11}`)
	o.HideChannel("3")
	if code, body := call("GET", "2", "", true); code != 200 || body != `{"id":"2","type":11}` {
		t.Fatalf("channel: %d %s", code, body)
	}
	if code, _ := call("GET", "3", "", true); code != 403 {
		t.Fatalf("hidden: %d", code)
	}
	if code, _ := call("GET", "4", "", true); code != 404 {
		t.Fatalf("unknown: %d", code)
	}
	o.RefuseBotPosts(true)
	if code, _ := call("POST", "1/messages", `{}`, true); code != 500 {
		t.Fatalf("refused: %d", code)
	}
}

func TestWaitFor(t *testing.T) {
	n := 0
	WaitFor(t, "three tries", func() bool { n++; return n >= 3 })
}
