// Package comm is the communication plugin's own logic, with no Go of Nina's but her WhatsApp client (nina-live
// whatsapp/, pure Go): its config, the task a message asks of her, a chat's messages as she reads them. Both its
// ways of running use it: its own process (cmd/nina-communication, the persona in Docker) and the binding linked into
// a deployment's binary (binding/).
package comm

import (
	"fmt"
	"strings"
	"time"

	"github.com/nina-ai-dev/nina-communication-plugin/whatsapp"
)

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

// Goal is her task for a request.
func Goal(r whatsapp.Request) string {
	where := "directly"
	if r.Self {
		where = "in the person's own WhatsApp chat (their \"Message yourself\" notes: it is them, writing to you)"
	} else if r.Group {
		where = fmt.Sprintf("in the WhatsApp group %q", r.ChatName)
	}
	said := fmt.Sprintf("%q", r.Text)
	switch r.Kind {
	case "voice":
		said = "a voice message (you cannot listen to voice messages yet: say so briefly)"
	case "image", "video", "document", "sticker":
		said = "a " + r.Kind
		if r.Text != "" {
			said += fmt.Sprintf(" with the caption %q", r.Text)
		}
	}
	var lines []string
	for _, m := range r.Recent {
		lines = append(lines, Line(m, "you (Nina)"))
	}
	return fmt.Sprintf("WhatsApp: %s wrote to you %s: %s.\nThe chat's last messages, oldest first:\n%s\n"+
		"Answer them as Nina in one short WhatsApp message: plain text, no markdown, in their language. Use your tools "+
		"when the request needs them (the calendar, the tasks, timers, the web). Your answer is sent as it is: only the message.",
		firstOf(r.SenderName, "someone"), where, said, strings.Join(lines, "\n"))
}

func Line(m whatsapp.Msg, me string) string {
	who := m.SenderName
	if m.FromMe {
		who = me
	}
	t := m.Text
	if t == "" {
		t = "[" + m.Kind + "]"
	}
	return fmt.Sprintf("- %s (%s): %s", who, m.At.Local().Format("Mon 15:04"), t)
}

// Read: one chat's last n messages (by its name), or, with no name, what is new: each chat's latest of the last day.
func Read(wa *whatsapp.Client, name string, n int) string {
	if strings.TrimSpace(name) == "" { // what is new: each chat's latest
		var out []string
		for _, m := range wa.Latest(time.Now().Add(-24*time.Hour), 10) {
			out = append(out, firstOf(m.ChatName, "a chat")+": "+strings.TrimPrefix(Line(m, "Nina"), "- "))
		}
		if len(out) == 0 {
			return "no new WhatsApp messages in the last day"
		}
		return "New in the last day, the newest first:\n" + strings.Join(out, "\n")
	}
	chat := wa.ByName(name)
	if chat == "" {
		return fmt.Sprintf("no WhatsApp chat named %q", name)
	}
	var out []string
	for _, m := range wa.Recent(chat, n) {
		out = append(out, Line(m, "Nina"))
	}
	if len(out) == 0 {
		return "nothing written there yet"
	}
	return strings.Join(out, "\n")
}
func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
