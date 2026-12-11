package testkit

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
)

// Discord's bot API, as Outside answers it once DiscordBot is called: a message posted in a channel or thread —
// POST /api/v10/channels/<id>/messages, as JSON or as multipart with
// payload_json and files[n] — kept and answered with an id; a channel read
// — GET /api/v10/channels/<id> — answered from SetChannel, else 404. A
// call with no "Bot " authorization is a 401. Without DiscordBot the bot
// API stays a host no test may reach, as before.

// BotPost is one message posted as a bot.
type BotPost struct {
	Channel         string
	Content         string
	Components      []map[string]any
	AllowedMentions map[string]any
	Files           []BotFile
	// Reference is the message_reference a reply carried.
	Reference map[string]any
}

// BotFile is one file a bot's message carried.
type BotFile struct {
	Name  string
	Type  string
	Bytes []byte
}

type discordBot struct {
	on       bool
	posts    []BotPost
	channels map[string]string
	hidden   map[string]bool
	refuse   bool
}

// DiscordBot makes Outside answer Discord's bot API.
func (o *Outside) DiscordBot() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.bot.on = true
	if o.bot.channels == nil {
		o.bot.channels = map[string]string{}
	}
}

// RefuseBotPosts makes every bot post fail with a 500 (or work again).
func (o *Outside) RefuseBotPosts(refuse bool) {
	o.mu.Lock()
	o.bot.refuse = refuse
	o.mu.Unlock()
}

// SetChannel is what GET /api/v10/channels/<id> answers, as Discord's JSON.
func (o *Outside) SetChannel(id, raw string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.bot.channels == nil {
		o.bot.channels = map[string]string{}
	}
	o.bot.channels[id] = raw
}

// HideChannel makes GET /api/v10/channels/<id> a 403, Missing Access, as
// Discord answers a bot for a channel it cannot see.
func (o *Outside) HideChannel(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.bot.hidden == nil {
		o.bot.hidden = map[string]bool{}
	}
	o.bot.hidden[id] = true
}

// BotPosts is every message posted as a bot, in order.
func (o *Outside) BotPosts() []BotPost {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]BotPost(nil), o.bot.posts...)
}

func (o *Outside) botOn() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.bot.on
}

func (o *Outside) botCall(req *http.Request, body []byte) (int, string) {
	if !strings.HasPrefix(req.Header.Get("Authorization"), "Bot ") {
		return 401, `{"message":"401: Unauthorized","code":0}`
	}
	rest := strings.TrimPrefix(req.URL.Path, "/api/v10/channels/")
	id, sub, _ := strings.Cut(rest, "/")
	switch {
	case req.Method == "GET" && sub == "":
		o.mu.Lock()
		raw, ok := o.bot.channels[id]
		hidden := o.bot.hidden[id]
		o.mu.Unlock()
		if hidden {
			return 403, `{"message":"Missing Access","code":50001}`
		}
		if !ok {
			return 404, `{"message":"Unknown Channel","code":10003}`
		}
		return 200, raw
	case req.Method == "POST" && sub == "messages":
		o.mu.Lock()
		refuse := o.bot.refuse
		o.mu.Unlock()
		if refuse {
			return 500, `{"message":"testkit refused this post"}`
		}
		post := BotPost{Channel: id}
		payload := body
		mt, params, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if mt == "multipart/form-data" {
			mr := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(p)
				if p.FormName() == "payload_json" {
					payload = b
				} else {
					post.Files = append(post.Files, BotFile{Name: p.FileName(), Type: p.Header.Get("Content-Type"), Bytes: b})
				}
			}
		}
		var msg struct {
			Content         string           `json:"content"`
			Components      []map[string]any `json:"components"`
			AllowedMentions map[string]any   `json:"allowed_mentions"`
			Reference       map[string]any   `json:"message_reference"`
		}
		json.Unmarshal(payload, &msg)
		post.Content, post.Components, post.AllowedMentions, post.Reference = msg.Content, msg.Components, msg.AllowedMentions, msg.Reference
		o.mu.Lock()
		o.bot.posts = append(o.bot.posts, post)
		n := len(o.bot.posts)
		o.mu.Unlock()
		return 200, fmt.Sprintf(`{"id":"9000000000000000%03d","channel_id":%q}`, n, id)
	}
	return 404, `{"message":"404: Not Found","code":0}`
}
