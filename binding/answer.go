package binding

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/nina-ai-dev/nina-live/tasks"
	"github.com/nina-ai-dev/nina-live/whatsapp"
)

// answer: a WhatsApp request to her task runner, as a quiet task (its result is the answer, no NOTE), with the
// chat's recent messages as its context.
func answer(task func(ctx context.Context, goal string) (string, error)) func(ctx context.Context, r whatsapp.Request) (string, error) {
	return func(ctx context.Context, r whatsapp.Request) (string, error) {
		if task == nil {
			return "", fmt.Errorf("whatsapp: no task runner")
		}
		return task(ctx, Goal(r))
	}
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
		lines = append(lines, line(m, "you (Nina)"))
	}
	return fmt.Sprintf("WhatsApp: %s wrote to you %s: %s.\nThe chat's last messages, oldest first:\n%s\n"+
		"Answer them as Nina in one short WhatsApp message: plain text, no markdown, in their language. Use your tools "+
		"when the request needs them (the calendar, the tasks, timers, the web). Your answer is sent as it is: only the message.",
		firstOf(r.SenderName, "someone"), where, said, strings.Join(lines, "\n"))
}

func line(m whatsapp.Msg, me string) string {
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

// readTool: what was written in a WhatsApp chat (her voice's and her tasks': "what did the office group say?");
// read only.
func readTool(wa *whatsapp.Client) tasks.Tool {
	return tasks.Tool{Name: "whatsapp_read", Domain: "whatsapp",
		Description: "The last messages of one of Nina's WhatsApp chats (a group, or a person who wrote to her), oldest first. " +
			"Without a chat (\"any new WhatsApp messages?\"): the chats someone wrote in during the last day, each with its " +
			"latest message, the newest first; never guess a chat's name. Read only.",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{
			"chat":  map[string]any{"type": "string", "description": "the group's or the person's name, as the person said it; leave it out for what is new"},
			"count": map[string]any{"type": "integer", "description": "how many messages (default 15)"}}},
		Call: func(ctx context.Context, a map[string]any) (string, string) {
			name, _ := a["chat"].(string)
			n := 15
			if f, ok := a["count"].(float64); ok && f > 0 {
				n = int(math.Min(f, 50))
			}
			if strings.TrimSpace(name) == "" { // what is new: each chat's latest
				var out []string
				for _, m := range wa.Latest(time.Now().Add(-24*time.Hour), 10) {
					out = append(out, firstOf(m.ChatName, "a chat")+": "+strings.TrimPrefix(line(m, "Nina"), "- "))
				}
				if len(out) == 0 {
					return "done", "no new WhatsApp messages in the last day"
				}
				return "done", "New in the last day, the newest first:\n" + strings.Join(out, "\n")
			}
			chat := wa.ByName(name)
			if chat == "" {
				return "done", fmt.Sprintf("no WhatsApp chat named %q", name)
			}
			var out []string
			for _, m := range wa.Recent(chat, n) {
				out = append(out, line(m, "Nina"))
			}
			if len(out) == 0 {
				return "done", "nothing written there yet"
			}
			return "done", strings.Join(out, "\n")
		}}
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
