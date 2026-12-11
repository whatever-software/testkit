package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A send shaped as Resend's client sends it is kept and answered with an id,
// and the page shows it, its HTML only inside the sandboxed frame.
func TestTheStubKeepsWhatResendWouldHaveSent(t *testing.T) {
	srv := httptest.NewServer(newMux(&box{}))
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL+"/emails", strings.NewReader(`{
		"from": "Example <hello@example.com>", "to": ["someone@example.test"],
		"reply_to": ["help@example.com"],
		"subject": "Your order — Test", "html": "<h2>Your order</h2><script>x()</script>"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var sent struct{ ID string }
	_ = json.NewDecoder(res.Body).Decode(&sent)
	res.Body.Close()
	if res.StatusCode != 200 || sent.ID != "stub-1" {
		t.Fatalf("send: %d %+v", res.StatusCode, sent)
	}

	res, err = http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	page := string(body)
	for _, want := range []string{"Your order — Test", "someone@example.test", "Example &lt;hello@example.com&gt;", "help@example.com", `<iframe sandbox srcdoc="&lt;h2&gt;Your order`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %q:\n%s", want, page)
		}
	}
	if strings.Contains(page, "<script>x()") {
		t.Error("the email's HTML reached the page's own markup")
	}
}

// Something that is not JSON is refused, as Resend refuses it.
func TestTheStubRefusesWhatIsNotJSON(t *testing.T) {
	srv := httptest.NewServer(newMux(&box{}))
	defer srv.Close()
	res, err := http.Post(srv.URL+"/emails", "application/json", strings.NewReader("nope"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status %d", res.StatusCode)
	}
}
