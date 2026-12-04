// nina-communication: the communication plugin as its own process (the user, 2026-12-03: "a binary is a plugin,
// shipped separately and stored on the mounted volume"). Her WhatsApp, a linked device on the person's number, runs
// here: whatsmeow and its libsignal (GPL-3.0) are in this binary, never in Nina's, and the boundary is HTTP both ways.
// Nina starts it from her plugin store (plugin.yaml process:) and:
//
//   - takes its tool (whatsapp_read) as an MCP server (POST /mcp);
//   - sees it as her WhatsApp channel (process.channel: whatsapp): her settings' card links it, shows its state and
//     the groups on her screen through /whatsapp/{info,link,unlink,refresh,show,shown};
//   - gets its events on her screens' stream (the QR while linking, a chat's messages: her Communication page) and
//     her settings redrawn when its state changes by itself (her panel's plugin_event, plugin_changed);
//   - answers a message to her as a quiet task of hers (plugin_task): the result comes back to POST /nina/answer and
//     is sent.
//
// Its environment (Nina sets it): NINA_PLUGIN_LISTEN, NINA_URL, NINA_PLUGIN_DATA (whatsapp.db there unless its config
// names a store), NINA_PLUGIN_TOKEN (on everything posted to her), NINA_PLUGIN_CONFIG (its settings, JSON: answer, keep,
// names, show, min_gap, per_hour; comm.ReadConfig).
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nina-ai-dev/nina-communication-plugin/comm"
	"github.com/nina-ai-dev/nina-communication-plugin/whatsapp"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	log.SetFlags(log.Ltime)
	listen := env("NINA_PLUGIN_LISTEN", "127.0.0.1:8792")
	nina := &Nina{URL: strings.TrimRight(env("NINA_URL", "http://127.0.0.1:8770"), "/"), Token: os.Getenv("NINA_PLUGIN_TOKEN")}
	data := env("NINA_PLUGIN_DATA", ".")
	var m map[string]any
	if s := os.Getenv("NINA_PLUGIN_CONFIG"); s != "" && s != "null" {
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			log.Fatalf("its config: %v", err)
		}
	}
	c, err := comm.ReadConfig(m)
	if err != nil {
		log.Fatal(err)
	}
	if !c.Enabled {
		log.Print("off (its config: enabled false)")
		select {}
	}
	store := filepath.Join(data, "whatsapp.db")
	if _, given := m["store"]; given {
		store = c.Store
	}
	ctx := context.Background()
	wa, err := whatsapp.Open(ctx, whatsapp.Config{Store: store, Names: c.Names, Show: c.Show, MinGap: c.MinGap, PerHour: c.PerHour,
		Mode: c.Answer, Keep: c.Keep,
		Answer:  func(ctx context.Context, r whatsapp.Request) (string, error) { return nina.Ask(ctx, comm.Goal(r)) },
		Log:     func(kind string, d map[string]any) { nina.Event(kind, d) },
		Changed: nina.Changed,
		Strain: func(err error) {
			if err != nil {
				log.Printf("her answer: %v", err)
			}
		}})
	if err != nil {
		log.Fatalf("whatsapp: %v", err)
	}
	if wa.LoggedIn() {
		go connect(ctx, wa, c)
	} else {
		log.Print("not linked yet: her settings' Communication card links it (Link a device: the QR on her screen)")
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", &MCP{Tools: []Tool{readTool(wa)}})
	mux.HandleFunc("/nina/answer", nina.answered)
	(&Settings{WA: wa, Connect: func() { go connect(ctx, wa, c) }}).routes(mux)
	log.Printf("nina-communication: MCP and her WhatsApp at http://%s; her panel %s; answers %s", listen, nina.URL, c.Answer)
	log.Fatal(http.ListenAndServe(listen, mux))
}

// connect: connected in the background, again after a failure (10 s, doubling to 5 min).
func connect(ctx context.Context, wa *whatsapp.Client, c comm.Config) {
	wait := 10 * time.Second
	for {
		err := wa.Connect(ctx)
		if err == nil {
			log.Printf("whatsapp: connected (answers: %s; keeps %v; shows %v)", c.Answer, c.Keep, wa.Shown())
			return
		}
		log.Printf("whatsapp: %v (again in %s)", err, wait)
		time.Sleep(wait)
		wait = min(2*wait, 5*time.Minute)
	}
}

// Nina is her panel, as this plugin calls it.
type Nina struct {
	URL, Token string
	HTTP       *http.Client
	mu         sync.Mutex
	waiting    map[string]chan answer
}

type answer struct{ Text, Error string }

func (n *Nina) do(action string, arg map[string]any) error {
	arg["token"] = n.Token
	a, _ := json.Marshal(arg)
	body, _ := json.Marshal(map[string]string{"action": action, "arg": string(a)})
	hc := n.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := hc.Post(n.URL+"/api/do", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("%s: %s %s", action, resp.Status, e.Error)
	}
	return nil
}

// Event: on her screens' stream (a card's).
func (n *Nina) Event(kind string, d map[string]any) {
	if err := n.do("plugin_event", map[string]any{"kind": kind, "data": d}); err != nil {
		log.Printf("her screens: %v", err)
	}
}

// Changed: her settings redrawn (linked, its groups read).
func (n *Nina) Changed() {
	if err := n.do("plugin_changed", map[string]any{}); err != nil {
		log.Printf("her settings: %v", err)
	}
}

// Ask: a goal as her quiet task; her answer comes to /nina/answer (five minutes at most).
func (n *Nina) Ask(ctx context.Context, goal string) (string, error) {
	b := make([]byte, 8)
	rand.Read(b)
	id := hex.EncodeToString(b)
	ch := make(chan answer, 1)
	n.mu.Lock()
	if n.waiting == nil {
		n.waiting = map[string]chan answer{}
	}
	n.waiting[id] = ch
	n.mu.Unlock()
	defer func() { n.mu.Lock(); delete(n.waiting, id); n.mu.Unlock() }()
	if err := n.do("plugin_task", map[string]any{"id": id, "goal": goal}); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	select {
	case a := <-ch:
		if a.Error != "" {
			return a.Text, errors.New(a.Error)
		}
		return a.Text, nil
	case <-ctx.Done():
		return "", fmt.Errorf("no answer from her: %w", ctx.Err())
	}
}

func (n *Nina) answered(w http.ResponseWriter, r *http.Request) {
	var a struct{ ID, Text, Error string }
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	n.mu.Lock()
	ch := n.waiting[a.ID]
	n.mu.Unlock()
	if ch == nil {
		http.Error(w, "no question "+a.ID, http.StatusNotFound)
		return
	}
	ch <- answer{Text: a.Text, Error: a.Error}
	w.Write([]byte("{}"))
}

// WA is what her settings use of the WhatsApp client (whatsapp.Client; tests: a fake).
type WA interface {
	Info() map[string]any
	StartLink(ctx context.Context) error
	Unlink(ctx context.Context) error
	RefreshGroups(ctx context.Context)
	SetShow(names []string)
	Shown() []string
	LoggedIn() bool
}

// Settings are her settings' card's calls (core.WhatsAppShows, through her persona's remoteWhatsApp).
type Settings struct {
	WA      WA
	Connect func() // after a link completes
}

func (s *Settings) routes(mux *http.ServeMux) {
	reply := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /whatsapp/info", func(w http.ResponseWriter, r *http.Request) { reply(w, s.WA.Info(), nil) })
	mux.HandleFunc("POST /whatsapp/link", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		was := s.WA.LoggedIn()
		err := s.WA.StartLink(ctx)
		if err == nil && !was && s.Connect != nil {
			go func() { // the link completes on the phone: connected once it has
				for i := 0; i < 120 && !s.WA.LoggedIn(); i++ {
					time.Sleep(time.Second)
				}
				if s.WA.LoggedIn() {
					s.Connect()
				}
			}()
		}
		reply(w, map[string]any{}, err)
	})
	mux.HandleFunc("POST /whatsapp/unlink", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reply(w, map[string]any{}, s.WA.Unlink(ctx))
	})
	mux.HandleFunc("POST /whatsapp/refresh", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s.WA.RefreshGroups(ctx)
		reply(w, map[string]any{}, nil)
	})
	mux.HandleFunc("POST /whatsapp/show", func(w http.ResponseWriter, r *http.Request) {
		var a struct {
			Show []string `json:"show"`
		}
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.WA.SetShow(a.Show)
		reply(w, map[string]any{}, nil)
	})
	mux.HandleFunc("POST /whatsapp/shown", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"show": s.WA.Shown()}, nil)
	})
}

// Tool is one MCP tool.
type Tool struct {
	Name, Description string
	Schema            map[string]any
	Call              func(ctx context.Context, args map[string]any) (string, bool) // its text; true: an error
}

func readTool(wa *whatsapp.Client) Tool {
	return Tool{Name: "whatsapp_read",
		Description: "The last messages of one of Nina's WhatsApp chats (a group, or a person who wrote to her), oldest first. " +
			"Without a chat (\"any new WhatsApp messages?\"): the chats someone wrote in during the last day, each with its " +
			"latest message, the newest first; never guess a chat's name. Read only.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"chat":  map[string]any{"type": "string", "description": "the group's or the person's name, as the person said it; leave it out for what is new"},
			"count": map[string]any{"type": "integer", "description": "how many messages (default 15)"}}},
		Call: func(ctx context.Context, a map[string]any) (string, bool) {
			name, _ := a["chat"].(string)
			n := 15
			if f, ok := a["count"].(float64); ok && f > 0 {
				n = int(math.Min(f, 50))
			}
			return comm.Read(wa, name, n), false
		}}
}

// MCP is the plugin's MCP server (streamable HTTP, JSON answers).
type MCP struct{ Tools []Tool }

func (s *MCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST JSON-RPC", http.StatusMethodNotAllowed)
		return
	}
	var q struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&q); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(q.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	out := map[string]any{"jsonrpc": "2.0", "id": q.ID}
	switch q.Method {
	case "initialize":
		b := make([]byte, 8)
		rand.Read(b)
		w.Header().Set("Mcp-Session-Id", hex.EncodeToString(b))
		out["result"] = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "nina-communication", "version": "0.2.0"}}
	case "ping":
		out["result"] = map[string]any{}
	case "tools/list":
		ts := []map[string]any{}
		for _, t := range s.Tools {
			ts = append(ts, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Schema})
		}
		out["result"] = map[string]any{"tools": ts}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		json.Unmarshal(q.Params, &p)
		text, isErr := "no tool "+p.Name, true
		for _, t := range s.Tools {
			if t.Name == p.Name {
				text, isErr = t.Call(r.Context(), p.Arguments)
			}
		}
		out["result"] = map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}
	default:
		out["error"] = map[string]any{"code": -32601, "message": "no method " + q.Method}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
