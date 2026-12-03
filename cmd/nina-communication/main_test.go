package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// her panel, as the plugin sees it: plugin_task posts her answer back to the plugin's /nina/answer (as her persona's
// procs.answer); the token must be the plugin's.
func fakePanel(t *testing.T, plugin func() string, reply func(goal string) (string, string)) (*httptest.Server, *[]string) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Action, Arg string }
		json.NewDecoder(r.Body).Decode(&a)
		var arg map[string]any
		json.Unmarshal([]byte(a.Arg), &arg)
		if arg["token"] != "tok" {
			http.Error(w, `{"error":"not a plugin of hers"}`, http.StatusBadRequest)
			return
		}
		mu.Lock()
		seen = append(seen, a.Action)
		mu.Unlock()
		if a.Action == "plugin_task" {
			text, errText := reply(arg["goal"].(string))
			go func() {
				b, _ := json.Marshal(map[string]string{"id": arg["id"].(string), "text": text, "error": errText})
				http.Post(plugin()+"/nina/answer", "application/json", bytes.NewReader(b))
			}()
		}
		w.Write([]byte("{}"))
	}))
	return srv, &seen
}

// A message's goal goes to her as a quiet task and her answer is what is sent. CONTROL: her task failing is an
// error, not a message.
func TestHerAnswerComesBackFromHer(t *testing.T) {
	n := &Nina{Token: "tok"}
	mux := http.NewServeMux()
	mux.HandleFunc("/nina/answer", n.answered)
	plugin := httptest.NewServer(mux)
	defer plugin.Close()
	panel, seen := fakePanel(t, func() string { return plugin.URL }, func(goal string) (string, string) {
		if strings.Contains(goal, "fail") {
			return "", "her model is busy"
		}
		return "Hi! It is 3 pm.", ""
	})
	defer panel.Close()
	n.URL = panel.URL
	got, err := n.Ask(context.Background(), "WhatsApp: Ana wrote to you: what time is it?")
	if err != nil || got != "Hi! It is 3 pm." {
		t.Fatalf("%q %v", got, err)
	}
	if got, err := n.Ask(context.Background(), "please fail"); err == nil || !strings.Contains(err.Error(), "busy") || got != "" {
		t.Errorf("CONTROL: her task failing: %q %v", got, err)
	}
	n.Event("wa_message", map[string]any{"text": "hi"})
	n.Changed()
	if strings.Join(*seen, ",") != "plugin_task,plugin_task,plugin_event,plugin_changed" {
		t.Errorf("posted %v", *seen)
	}
	n.Token = "other"
	if _, err := n.Ask(context.Background(), "x"); err == nil {
		t.Error("CONTROL: another token was taken")
	}
}

type fakeWA struct {
	linked bool
	show   []string
	calls  []string
}

func (f *fakeWA) Info() map[string]any                { return map[string]any{"linked": f.linked} }
func (f *fakeWA) StartLink(ctx context.Context) error { f.calls = append(f.calls, "link"); return nil }
func (f *fakeWA) Unlink(ctx context.Context) error {
	f.calls = append(f.calls, "unlink")
	f.linked = false
	return nil
}
func (f *fakeWA) RefreshGroups(ctx context.Context) { f.calls = append(f.calls, "refresh") }
func (f *fakeWA) SetShow(n []string)                { f.show = n }
func (f *fakeWA) Shown() []string                   { return f.show }
func (f *fakeWA) LoggedIn() bool                    { return f.linked }

// Her settings' card's calls reach the WhatsApp client: its state, linking, the groups on her screen.
func TestHerSettingsCardDrivesItsWhatsApp(t *testing.T) {
	wa := &fakeWA{linked: true}
	mux := http.NewServeMux()
	(&Settings{WA: wa}).routes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	post := func(path string, body any) map[string]any {
		b, _ := json.Marshal(body)
		resp, err := http.Post(srv.URL+path, "application/json", bytes.NewReader(b))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %v %v", path, resp, err)
		}
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		return out
	}
	if post("/whatsapp/info", nil)["linked"] != true {
		t.Error("its state")
	}
	post("/whatsapp/show", map[string]any{"show": []string{"Office", "Pero Theia"}})
	if s := post("/whatsapp/shown", nil)["show"].([]any); len(s) != 2 || s[0] != "Office" {
		t.Errorf("shown %v", s)
	}
	post("/whatsapp/refresh", nil)
	post("/whatsapp/unlink", nil)
	if strings.Join(wa.calls, ",") != "refresh,unlink" || post("/whatsapp/info", nil)["linked"] != false {
		t.Errorf("calls %v, state %v", wa.calls, wa.Info())
	}
}
