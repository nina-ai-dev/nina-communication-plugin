// Package binding is the communication plugin's Go part (nina-live plugin/: it registers "communication"): Nina's
// WhatsApp, her own chat on the person's number as a linked device (nina-live whatsapp/). Installed from her
// Plugins card, it brings the channel, its read tool (whatsapp_read), its step in her guided setup (link her
// device by its QR) and, from web/, the WhatsApp card (2026-11-29: the user, "a communication plugin should bring
// the WhatsApp configuration interface, but it should be installed first").
//
// Its config (her Plugins card's settings, else nina.yaml's old whatsapp: section):
//
//	enabled: true                       # false: installed but off
//	store: ~/.local/share/nina/whatsapp.db
//	answer: self                        # self (only the number's own "Message yourself" chat; the default) | named | none
//	keep: [self]                        # chats kept: self, names, all
//	names: [nina]  show: [Office]  min_gap: 10s  per_hour: 30
package binding

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nina-ai-dev/nina-live/plugin"
	"github.com/nina-ai-dev/nina-live/setup"
	"github.com/nina-ai-dev/nina-live/whatsapp"
)

func init() { plugin.Register(comm{}) }

type comm struct{}

func (comm) Name() string { return "communication" }

// Config is the plugin's config, read from its map.
type Config struct {
	Enabled bool
	Store   string
	Answer  string
	Keep    []string
	Names   []string
	Show    []string
	MinGap  time.Duration
	PerHour int
}

// ReadConfig is the plugin's config from its map (a missing value: its default; enabled unless false).
func ReadConfig(m map[string]any) (Config, error) {
	c := Config{Enabled: true, Store: "~/.local/share/nina/whatsapp.db", Answer: "self"}
	if v, ok := m["enabled"].(bool); ok {
		c.Enabled = v
	}
	if v, _ := m["store"].(string); v != "" {
		c.Store = v
	}
	if v, _ := m["answer"].(string); v != "" {
		switch v {
		case "self", "named", "none":
			c.Answer = v
		default:
			return c, fmt.Errorf("answer %q: self, named or none", v)
		}
	}
	c.Keep, c.Names, c.Show = strs(m["keep"]), strs(m["names"]), strs(m["show"])
	switch v := m["min_gap"].(type) {
	case string:
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, fmt.Errorf("min_gap %q: %w", v, err)
		}
		c.MinGap = d
	case int:
		c.MinGap = time.Duration(v) * time.Second
	case float64:
		c.MinGap = time.Duration(v * float64(time.Second))
	}
	switch v := m["per_hour"].(type) {
	case int:
		c.PerHour = v
	case float64:
		c.PerHour = int(v)
	}
	return c, nil
}

// strs is a list of strings from YAML's or JSON's ([]any) or Go's ([]string); a string: comma separated (her
// Plugins card's text fields: "self, Office").
func strs(v any) []string {
	switch l := v.(type) {
	case []string:
		return l
	case string:
		var out []string
		for _, s := range strings.Split(l, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		var out []string
		for _, x := range l {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// Wire opens her WhatsApp (linked or not: her screens link it) and gives her its channel and its read tool.
func (comm) Wire(ctx context.Context, env plugin.Env, w *plugin.Wiring) error {
	c, err := ReadConfig(env.Config)
	if err != nil {
		return err
	}
	if !c.Enabled {
		return nil
	}
	expand := env.Expand
	if expand == nil {
		expand = func(s string) string { return s }
	}
	logf := env.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	wc, err := whatsapp.Open(ctx, whatsapp.Config{Store: expand(c.Store), Names: c.Names, Show: c.Show, MinGap: c.MinGap,
		PerHour: c.PerHour, Mode: c.Answer, Keep: c.Keep, Answer: answer(env.Task),
		Log: func(kind string, d map[string]any) {
			if env.Event != nil {
				env.Event(kind, d)
			}
		},
		Changed: func() {
			if env.Changed != nil {
				env.Changed()
			}
		},
		Strain: func(err error) {
			if env.Strain != nil {
				env.Strain("whatsapp", err)
			}
		}})
	if err != nil {
		return fmt.Errorf("whatsapp: %w", err)
	}
	if !wc.LoggedIn() {
		logf("whatsapp: not linked yet (her WhatsApp card: Link a device; or nina-whatsapp link-qr)")
	}
	w.Tools = append(w.Tools, readTool(wc))
	w.Channels = append(w.Channels, &Channel{Client: wc, c: c, logf: logf})
	return nil
}

// Integrations: her device linked, a step of her guided setup.
func (comm) Integrations() []setup.Integration {
	check := func(_ context.Context, s *setup.Setup, _ string) setup.Result {
		var w setup.WhatsApp
		if s.WhatsApp != nil {
			w = s.WhatsApp()
		}
		if w == nil {
			return setup.Result{Detail: "WhatsApp is off (the communication plugin's settings: enabled)"}
		}
		if w.Linked() {
			return setup.Result{OK: true, Detail: "my device is linked"}
		}
		return setup.Result{Detail: "not linked yet"}
	}
	return []setup.Integration{{ID: "whatsapp", Title: "WhatsApp", Why: "her own chat on your number: messages to and from her", Optional: true,
		Status: func(ctx context.Context, s *setup.Setup) setup.Result { return check(ctx, s, "") },
		Steps: []setup.Step{{
			ID: "link", Title: "Link her as a device", Input: "whatsapp",
			Text: "Show the code; on the phone: WhatsApp, Settings, Linked devices, Link a device; scan it.",
			Say: "Press Show the code. Then on your phone open WhatsApp, go to Settings, Linked devices, and press Link a device. Point the phone at the code on my screen. " +
				"When it is linked I will say so.",
			Check: check,
		}}}}
}

// Channel is her WhatsApp as she runs it: her settings' (the groups on her screen, linking: the client's own
// methods) and her setup's (Linked, StartLink).
type Channel struct {
	*whatsapp.Client
	c    Config
	logf func(string, ...any)
}

func (*Channel) Name() string { return "whatsapp" }

// Linked: her device is linked.
func (ch *Channel) Linked() bool {
	l, _ := ch.Info()["linked"].(bool)
	return l
}

// Start connects in the background, again after a failure (a DNS hiccup at the start had left her offline, and
// its 10 s dial had held her panel's start, 2026-11-27); unlinked, her screens link it (StartLink).
func (ch *Channel) Start(ctx context.Context) {
	if !ch.LoggedIn() {
		return
	}
	go func() {
		wait := 10 * time.Second
		for {
			err := ch.Connect(ctx)
			if err == nil {
				ch.logf("whatsapp: connected (answers: %s; keeps %v; shows %v)", ch.c.Answer, ch.c.Keep, ch.c.Show)
				return
			}
			ch.logf("whatsapp: %v (again in %s)", err, wait)
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = min(2*wait, 5*time.Minute)
		}
	}()
}
