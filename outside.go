package testkit

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// Mail is one message as Resend was asked to send it.
type Mail struct {
	From    string            `json:"from"`
	To      []string          `json:"to"`
	Subject string            `json:"subject"`
	HTML    string            `json:"html"`
	Text    string            `json:"text"`
	ReplyTo any               `json:"reply_to"`
	Headers map[string]string `json:"headers"`
	// Attachments as Resend was given them: by path (Resend fetches it) or
	// content, inline when ContentID is set
	Attachments []MailAttachment `json:"attachments"`
}

// MailAttachment is one attachment of a Mail.
type MailAttachment struct {
	Filename    string `json:"filename"`
	Path        string `json:"path"`
	ContentType string `json:"content_type"`
	ContentID   string `json:"content_id"`
}

// Outside stands in for the services a web service posts to: slack.com,
// api.resend.com and discord.com's webhooks out of the box, plus anything
// Handle is given.
//
// An unexpected host is an error rather than a default 200, and that is the
// point of it. A handler that grows a new outbound leg — a second webhook, an
// analytics ping — fails the test until someone says what that leg is, instead
// of quietly reaching a real service from a test run.
type Outside struct {
	mu       sync.Mutex
	slack    []map[string]string
	mails    []Mail
	discord  []DiscordMessage
	handlers map[string]func(*http.Request, []byte) (int, string)
	headers  map[string]http.Header
	requests []*http.Request
	// bot is Discord's bot API, off until DiscordBot (discordbot.go)
	bot discordBot
}

// DiscordMessage is one post to a Discord webhook: the webhook's path
// (/api/webhooks/<id>/<token>), what it said, and whom it allowed to be
// mentioned.
type DiscordMessage struct {
	Webhook         string         `json:"-"`
	Content         string         `json:"content"`
	AllowedMentions map[string]any `json:"allowed_mentions"`
}

// NewOutside answers for Slack, Resend and Discord's webhooks and nothing else.
func NewOutside() *Outside {
	return &Outside{handlers: map[string]func(*http.Request, []byte) (int, string){}}
}

// Handle teaches Outside one more host. The function is given the request and
// its body, and returns the status and body to answer with.
func (o *Outside) Handle(host string, fn func(*http.Request, []byte) (int, string)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.handlers[host] = fn
}

// HandleHeaders sets the headers a Handle'd host answers with, in place of
// the default Content-Type: application/json (an image's HEAD, say).
func (o *Outside) HandleHeaders(host string, h http.Header) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.headers == nil {
		o.headers = map[string]http.Header{}
	}
	o.headers[host] = h
}

// Client is an http.Client that reaches nothing but this Outside, for handing
// to the code under test in place of its usual client.
func (o *Outside) Client() *http.Client { return &http.Client{Transport: o} }

func (o *Outside) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}

	o.mu.Lock()
	o.requests = append(o.requests, req)
	extra := o.handlers[req.URL.Host]
	header := o.headers[req.URL.Host]
	o.mu.Unlock()
	if header == nil || extra == nil {
		header = http.Header{"Content-Type": {"application/json"}}
	}

	status, reply := 200, ""
	switch {
	case extra != nil:
		// A host taught with Handle wins, even over the built-ins — that is
		// how a test makes Resend or Slack fail.
		status, reply = extra(req, body)
	case req.URL.Host == "slack.com":
		var msg map[string]string
		json.Unmarshal(body, &msg)
		o.mu.Lock()
		o.slack = append(o.slack, msg)
		o.mu.Unlock()
		reply = `{"ok":true}`
	case req.URL.Host == "api.resend.com":
		var mail Mail
		json.Unmarshal(body, &mail)
		o.mu.Lock()
		o.mails = append(o.mails, mail)
		o.mu.Unlock()
		reply = `{"id":"test"}`
	case req.URL.Host == "discord.com" && strings.HasPrefix(req.URL.Path, "/api/v10/channels/") && o.botOn():
		status, reply = o.botCall(req, body)
	case req.URL.Host == "discord.com" && (strings.HasPrefix(req.URL.Path, "/api/webhooks/") || strings.HasPrefix(req.URL.Path, "/api/v10/webhooks/")):
		// Only webhooks: the rest of discord.com is still somewhere a test
		// must not reach. A webhook answers 204 with no body, as Discord does.
		var msg DiscordMessage
		json.Unmarshal(body, &msg)
		msg.Webhook = req.URL.Path
		o.mu.Lock()
		o.discord = append(o.discord, msg)
		o.mu.Unlock()
		status = 204
	default:
		return nil, fmt.Errorf("testkit: unexpected outbound request to %s — teach Outside about it with Handle, or stop the code under test from making it", req.URL)
	}

	return &http.Response{
		StatusCode: status,
		Header:     header.Clone(),
		Body:       io.NopCloser(strings.NewReader(reply)),
		Request:    req,
	}, nil
}

// SlackMessages is every chat.postMessage payload, in the order they were sent.
func (o *Outside) SlackMessages() []map[string]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]map[string]string(nil), o.slack...)
}

// DiscordMessages is every webhook post, in the order they were sent.
func (o *Outside) DiscordMessages() []DiscordMessage {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]DiscordMessage(nil), o.discord...)
}

// Mails is every message handed to Resend.
func (o *Outside) Mails() []Mail {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]Mail(nil), o.mails...)
}

// Sent is how many requests left through this Outside in total, for asserting
// that a rejected request notified nobody.
func (o *Outside) Sent() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.requests)
}
