package binding

import (
	"context"
	"fmt"
	"math"

	"github.com/nina-ai-dev/nina-communication-plugin/comm"
	"github.com/nina-ai-dev/nina-live/tasks"
	"github.com/nina-ai-dev/nina-communication-plugin/whatsapp"
)

// answer: a WhatsApp request to her task runner, as a quiet task (its result is the answer, no NOTE), with the
// chat's recent messages as its context.
func answer(task func(ctx context.Context, goal string) (string, error)) func(ctx context.Context, r whatsapp.Request) (string, error) {
	return func(ctx context.Context, r whatsapp.Request) (string, error) {
		if task == nil {
			return "", fmt.Errorf("whatsapp: no task runner")
		}
		return task(ctx, comm.Goal(r))
	}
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
			return "done", comm.Read(wa, name, n)
		}}
}
