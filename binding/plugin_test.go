package binding

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nina-ai-dev/nina-live/core"
	"github.com/nina-ai-dev/nina-live/plugin"
	"github.com/nina-ai-dev/nina-live/setup"
	"github.com/nina-ai-dev/nina-live/whatsapp"
)

// Installed with no settings, she answers only in the person's own chat; the old section's values are read as given.
func TestConfig(t *testing.T) {
	c, err := ReadConfig(nil)
	if err != nil || !c.Enabled || c.Answer != "self" || !strings.HasSuffix(c.Store, "whatsapp.db") {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	c, err = ReadConfig(map[string]any{"enabled": true, "answer": "named", "keep": []any{"self", "Office"}, "min_gap": "3s", "per_hour": 12.0, "show": "Office, Pero Theia ,"})
	if err != nil || c.Answer != "named" || len(c.Keep) != 2 || c.MinGap != 3*time.Second || c.PerHour != 12 || len(c.Show) != 2 || c.Show[1] != "Pero Theia" {
		t.Fatalf("given: %+v %v", c, err)
	}
	if _, err := ReadConfig(map[string]any{"answer": "everyone"}); err == nil {
		t.Fatal("a mode that is none of self, named, none: no error")
	}
	if c, _ := ReadConfig(map[string]any{"enabled": false}); c.Enabled {
		t.Fatal("enabled: false, still on")
	}
}

// Wired, it brings her channel (her settings' and her setup's WhatsApp) and its read tool; her events and her task
// runner are the Env's; off, nothing.
func TestWire(t *testing.T) {
	p, ok := plugin.Lookup("communication")
	if !ok {
		t.Fatal("not registered")
	}
	store := filepath.Join(t.TempDir(), "wa.db")
	var w plugin.Wiring
	env := plugin.Env{Name: "communication", Config: map[string]any{"store": store}, Logf: t.Logf}
	if err := p.(plugin.Wirer).Wire(context.Background(), env, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Channels) != 1 || len(w.Tools) != 1 || w.Tools[0].Name != "whatsapp_read" {
		t.Fatalf("channels %d, tools %v", len(w.Channels), w.Tools)
	}
	ch := w.Channels[0]
	if _, ok := ch.(core.WhatsAppShows); !ok {
		t.Fatal("not her settings' WhatsApp")
	}
	sw, ok := ch.(setup.WhatsApp)
	if !ok || sw.Linked() {
		t.Fatalf("setup's WhatsApp: %v, linked %v", ok, ok && sw.Linked())
	}
	ch.Start(context.Background()) // unlinked: returns, no connection
	var off plugin.Wiring
	env.Config = map[string]any{"store": store, "enabled": false}
	if err := p.(plugin.Wirer).Wire(context.Background(), env, &off); err != nil || len(off.Channels) != 0 {
		t.Fatalf("off: %v %v", off.Channels, err)
	}
}

// Her guided setup's step links her device through the setup's WhatsApp.
func TestIntegration(t *testing.T) {
	ins := comm{}.Integrations()
	if len(ins) != 1 || ins[0].ID != "whatsapp" || ins[0].Steps[0].Input != "whatsapp" {
		t.Fatalf("%+v", ins)
	}
	s := &setup.Setup{}
	if r := ins[0].Status(context.Background(), s); r.OK {
		t.Fatal("no WhatsApp: OK")
	}
	s.WhatsApp = func() setup.WhatsApp { return linked{} }
	if r := ins[0].Status(context.Background(), s); !r.OK {
		t.Fatalf("linked: %+v", r)
	}
}

type linked struct{}

func (linked) Linked() bool                        { return true }
func (linked) StartLink(ctx context.Context) error { return nil }

// Her task for a request names where it was written and gives the chat's last messages.
func TestGoal(t *testing.T) {
	g := Goal(whatsapp.Request{Self: true, Msg: whatsapp.Msg{Text: "buy milk?", SenderName: "Ana"},
		Recent: []whatsapp.Msg{{SenderName: "Ana", Text: "hi", At: time.Now()}, {FromMe: true, Text: "hello", At: time.Now()}}})
	for _, w := range []string{"Message yourself", `"buy milk?"`, "- Ana (", "- you (Nina) ("} {
		if !strings.Contains(g, w) {
			t.Fatalf("no %q in %s", w, g)
		}
	}
	r, err := answer(func(_ context.Context, goal string) (string, error) { return "ok", nil })(context.Background(), whatsapp.Request{Msg: whatsapp.Msg{Text: "x"}})
	if err != nil || r != "ok" {
		t.Fatal(r, err)
	}
	if _, err := answer(nil)(context.Background(), whatsapp.Request{}); err == nil {
		t.Fatal("no task runner: no error")
	}
}
