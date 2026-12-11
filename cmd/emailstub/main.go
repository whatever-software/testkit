// emailstub is a small stand-in for Resend for running a service on your own
// machine: start it beside the service (in docker compose, say) and point the
// service's Resend client at it (RESEND_BASE_URL, which resend-go reads
// itself).
//
//	POST /emails   what the service sends: kept, answered with an id as Resend does
//	GET  /         every email kept, newest first, each drawn as it would
//	               look in an inbox: http://localhost:5555
//
// Nothing is sent anywhere. Emails are kept in memory, so a restart empties
// the list. Any API key is taken. PORT is the port to listen on (default
// 5555).
package main

import (
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"sync"
	"time"
)

// email is the part of Resend's send request the page shows.
type email struct {
	ID      string    `json:"-"`
	At      time.Time `json:"-"`
	From    string    `json:"from"`
	To      []string  `json:"to"`
	Cc      []string  `json:"cc"`
	ReplyTo []string  `json:"reply_to"`
	Subject string    `json:"subject"`
	HTML    string    `json:"html"`
	Text    string    `json:"text"`
}

type box struct {
	mu   sync.Mutex
	kept []email
}

func main() {
	addr := ":" + env("PORT", "5555")
	log.Printf("emailstub: the emails at http://localhost%s", addr)
	log.Fatal(http.ListenAndServe(addr, newMux(&box{})))
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func newMux(b *box) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /emails", b.send)
	mux.HandleFunc("GET /{$}", b.page)
	return mux
}

func (b *box) send(w http.ResponseWriter, r *http.Request) {
	var e email
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 10<<20)).Decode(&e); err != nil {
		http.Error(w, `{"message":"not JSON"}`, http.StatusUnprocessableEntity)
		return
	}
	b.mu.Lock()
	e.ID = fmt.Sprintf("stub-%d", len(b.kept)+1)
	e.At = time.Now()
	b.kept = append(b.kept, e)
	b.mu.Unlock()
	log.Printf("emailstub: %s to %v: %s", e.ID, e.To, e.Subject)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"id": e.ID})
}

func (b *box) page(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	list := make([]email, 0, len(b.kept))
	for i := len(b.kept) - 1; i >= 0; i-- {
		list = append(list, b.kept[i])
	}
	b.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTmpl.Execute(w, list); err != nil {
		log.Printf("emailstub: page: %v", err)
	}
}

// Each email's HTML is drawn in a sandboxed frame (no scripts, no forms), as
// a mail client would, and is never mixed into this page's own markup.
var pageTmpl = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Emails ({{len .}})</title>
<style>
body{font:15px/1.4 system-ui,sans-serif;margin:0;background:#f4f4f2;color:#222}
header{padding:16px 20px;background:#fff;border-bottom:1px solid #ddd}
h1{font-size:18px;margin:0}
p.note{margin:4px 0 0;color:#666;font-size:13px}
article{background:#fff;margin:16px 20px;border:1px solid #ddd;border-radius:8px;overflow:hidden}
dl{display:grid;grid-template-columns:max-content 1fr;gap:2px 12px;margin:0;padding:12px 16px;border-bottom:1px solid #eee}
dt{color:#777}dd{margin:0}
iframe{width:100%;height:480px;border:0}
pre{margin:0;padding:12px 16px;white-space:pre-wrap}
</style></head><body>
<header><h1>Emails the service would have sent ({{len .}})</h1>
<p class="note">Nothing here was sent. Newest first; reload for new ones. A restart of the stub empties the list.</p></header>
{{range .}}<article>
<dl><dt>Subject</dt><dd><strong>{{.Subject}}</strong></dd>
<dt>From</dt><dd>{{.From}}</dd>
<dt>To</dt><dd>{{range $i, $t := .To}}{{if $i}}, {{end}}{{$t}}{{end}}</dd>
{{if .Cc}}<dt>Cc</dt><dd>{{range $i, $t := .Cc}}{{if $i}}, {{end}}{{$t}}{{end}}</dd>{{end}}
{{if .ReplyTo}}<dt>Reply to</dt><dd>{{range $i, $t := .ReplyTo}}{{if $i}}, {{end}}{{$t}}{{end}}</dd>{{end}}
<dt>At</dt><dd>{{.At.Format "Jan 2, 3:04:05 pm"}} ({{.ID}})</dd></dl>
{{if .HTML}}<iframe sandbox srcdoc="{{.HTML}}"></iframe>{{else}}<pre>{{.Text}}</pre>{{end}}
</article>{{else}}<article><pre>No emails yet.</pre></article>{{end}}
</body></html>`))
