package moduletest

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"

	"github.com/nina-ai-dev/nina-communication-plugin/internal/fakewa"
)

// The communication tests' layer 1 (s-d94b4fc0): each kind of message as her channel layer gets it, a burst, and an
// answer across a reconnect. Whom she answers is her channel layer's (nina-live chat/, layer 2); here, what the module
// gives it and what it sends.

// withAda links the module, puts the phone's keys on the server (her answers carry the phone a copy) and begins Ada's
// session with it: a module ready to receive from Ada and answer her.
func withAda(t *testing.T) (*fakewa.Server, *nina, *fakewa.Conn, *peer, *peer) {
	t.Helper()
	srv := fakewa.New(t)
	srv.Mu.Lock()
	srv.Devices[adaLID.String()] = []uint16{0}
	srv.Devices[herLID.String()] = []uint16{0, uint16(herDev)}
	srv.Mu.Unlock()
	n := load(t, srv, t.TempDir(), map[string]string{"NINA_PLUGIN_CONFIG": `{"answer":"named","names":["nina"]}`})
	c, _ := linkByCode(t, srv, n)
	ph := newPeer(t, srv, ad(herLID, 0))
	pks, err := ph.dev.PreKeys.GetOrGenPreKeys(ph.ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	srv.Mu.Lock()
	srv.Bundles[herLID.String()] = &fakewa.Bundle{Reg: ph.dev.RegistrationID, Identity: *ph.dev.IdentityKey.Pub,
		SignedID: ph.dev.SignedPreKey.KeyID, Signed: *ph.dev.SignedPreKey.Pub, Sig: *ph.dev.SignedPreKey.Signature,
		PrekeyID: pks[0].KeyID, Prekey: *pks[0].Pub}
	srv.Mu.Unlock()
	ada := newPeer(t, srv, ad(adaLID, 0))
	ada.session(t, srv)
	return srv, n, c, ph, ada
}

// fromAda is Ada's message with this id, sealed to her device.
func fromAda(t *testing.T, ada *peer, id string, m *waE2E.Message) waBinary.Node {
	t.Helper()
	return waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"from": adaPN, "sender_lid": adaLID, "id": id, "t": "1700000000",
		"notify": "Ada", "type": "text"}, Content: []waBinary.Node{ada.seal(t, m)}}
}

// given: the message of this id her channel layer got (nil: none).
func (n *nina) given(id string) map[string]any {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, m := range n.in {
		if m["id"] == id {
			return m
		}
	}
	return nil
}

// TestEachKindOfMessageAsHerChannelGetsIt: what she gets of each kind of message (plan 1.2, 1.4). A quote is a reply
// to that message; a picture, a voice note, a document come with their kind and their caption or name; a message in a
// vanishing chat is its message; long text is cut at a character, never inside one; Hebrew, Devanagari and emoji come
// as written; the number's own words from its phone to Ada are "me" (never answered). Not messages of the chat, never
// given: a reaction, an edit, a deletion (each followed by a plain message that is given: CONTROL that the module read
// on past them). CONTROL: Ada's own words carry no "me".
func TestEachKindOfMessageAsHerChannelGetsIt(t *testing.T) {
	_, n, c, ph, ada := withAda(t)
	long := strings.Repeat("ä", 20000) // 40000 bytes: past what is given (32 KiB)
	cases := []struct {
		id   string
		m    *waE2E.Message
		want func(map[string]any) string // "" when right
	}{
		{"Q1", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("yes, that one"),
			ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("H1"), Participant: proto.String(herPN.String()),
				QuotedMessage: &waE2E.Message{Conversation: proto.String("shall I book it?")}}}},
			func(m map[string]any) string {
				if m["reply_to"] != "H1" || m["text"] != "yes, that one" || m["type"] != "text" {
					return "a quote"
				}
				return ""
			}},
		{"I1", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg")}},
			func(m map[string]any) string {
				if m["type"] != "image" || m["text"] != "" {
					return "a picture without a caption"
				}
				return ""
			}},
		{"I2", &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("the receipt")}},
			func(m map[string]any) string {
				if m["type"] != "image" || m["text"] != "the receipt" {
					return "a picture's caption"
				}
				return ""
			}},
		{"V1", &waE2E.Message{AudioMessage: &waE2E.AudioMessage{PTT: proto.Bool(true), Seconds: proto.Uint32(4)}},
			func(m map[string]any) string {
				if m["type"] != "voice" || m["text"] != "" {
					return "a voice note"
				}
				return ""
			}},
		{"F1", &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("plan.pdf")}},
			func(m map[string]any) string {
				if m["type"] != "document" || m["text"] != "plan.pdf" {
					return "a document by its name"
				}
				return ""
			}},
		{"X1", &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{Conversation: proto.String("this vanishes")}}},
			func(m map[string]any) string {
				if m["text"] != "this vanishes" {
					return "a message in a vanishing chat"
				}
				return ""
			}},
		{"L1", &waE2E.Message{Conversation: proto.String(long)},
			func(m map[string]any) string {
				s, _ := m["text"].(string)
				if len(s) == 0 || len(s) > 32<<10 || !utf8.ValidString(s) || !strings.HasPrefix(long, s) {
					return fmt.Sprintf("long text (%d bytes given)", len(s))
				}
				return ""
			}},
		{"U1", &waE2E.Message{Conversation: proto.String("שלום 👋🏽 नमस्ते, ça va?")},
			func(m map[string]any) string {
				if m["text"] != "שלום 👋🏽 नमस्ते, ça va?" {
					return "Hebrew, Devanagari and emoji"
				}
				return ""
			}},
	}
	for _, k := range cases {
		c.Send(fromAda(t, ada, k.id, k.m))
		m := n.chat(t, k.id)
		if why := k.want(m); why != "" {
			t.Errorf("%s: %s: %v", k.id, why, m)
		}
		if m["me"] != nil || m["chat"] != adaPN.String() || m["kind"] != "direct" { // CONTROL: Ada's are not "me"
			t.Errorf("%s: Ada's message as given: %v", k.id, m)
		}
	}

	// not messages of the chat: a reaction, an edit, a deletion; then a plain message, given
	key := &waCommon.MessageKey{RemoteJID: proto.String(adaPN.String()), FromMe: proto.Bool(false), ID: proto.String("Q1")}
	for _, k := range []struct {
		id string
		m  *waE2E.Message
	}{
		{"R1", &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: key, Text: proto.String("👍")}}},
		{"E1", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Key: key, Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
			EditedMessage: &waE2E.Message{Conversation: proto.String("yes, the other one")}}}},
		{"D1", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Key: key, Type: waE2E.ProtocolMessage_REVOKE.Enum()}}},
	} {
		c.Send(fromAda(t, ada, k.id, k.m))
	}
	c.Send(fromAda(t, ada, "P1", &waE2E.Message{Conversation: proto.String("and one more")}))
	if m := n.chat(t, "P1"); m["text"] != "and one more" { // CONTROL: read on past them
		t.Errorf("the plain message after them: %v", m)
	}
	for _, id := range []string{"R1", "E1", "D1"} {
		if m := n.given(id); m != nil {
			t.Errorf("%s given to her as a message: %v", id, m)
		}
	}

	// the number's own words from its phone, to Ada: "me", in Ada's chat (the phone's session with her device begun
	// by her answer's copy to it, as on a real number)
	code, ans := n.ui(t, "POST", "/chat/send", `{"chat":"`+adaPN.String()+`","text":"Noted."}`)
	if code != 200 {
		t.Fatalf("her answer: %d %v", code, ans)
	}
	sent := c.Expect(t, waitFor, "her answer", func(x *waBinary.Node) bool { return x.Tag == "message" && x.Attrs["id"] == ans["id"] })
	ph.open(t, child(toOf(sent, ad(herLID, 0)), "enc"))
	c.Send(waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"from": herPN, "id": "O1", "t": "1700000005", "notify": "Grace Hopper", "type": "text"},
		Content: []waBinary.Node{ph.seal(t, &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{DestinationJID: proto.String(adaPN.String()),
			Message: &waE2E.Message{Conversation: proto.String("see you at six")}}})}})
	// the account's whole name, as its own messages carry it: the name her messages carry (nina-live chat Settings.Account;
	// the user, 2026-12-18: a persona never renames the account). CONTROL: Ada's name never is.
	defer func() {
		if !n.has("chat_set", `"account":"Grace Hopper"`) {
			t.Errorf("the account's name not given to her channel layer: %v", n.tell)
		}
		if n.has("chat_set", `"account":"Ada"`) {
			t.Errorf("CONTROL: Ada's name given as the account's: %v", n.tell)
		}
	}()
	if m := n.chat(t, "O1"); m["me"] != true || m["chat"] != adaPN.String() || m["text"] != "see you at six" || m["self"] != nil {
		t.Errorf("the number's own words to Ada from its phone: %v", m)
	}
}

// TestABurstIsGivenWholeAndInOrder: ten messages from Ada in a moment (plan 1.5): each given to her channel layer once,
// in the order sent, each with its receipt; and her answer goes while they come. Whether she answers each, one turn
// at a time, is her channel layer's (nina-live chat: c69e85a, b464c84); the deadlock of a yes told within chat_in is
// her host's (nina-live 3187f07).
func TestABurstIsGivenWholeAndInOrder(t *testing.T) {
	_, n, c, _, ada := withAda(t)
	start := time.Now()
	for i := range 10 {
		c.Send(fromAda(t, ada, fmt.Sprint("B", i), &waE2E.Message{Conversation: proto.String(fmt.Sprint("address ", i, "@example.org"))}))
		if i == 4 { // her answer to the first, while the rest come
			if code, ans := n.ui(t, "POST", "/chat/send", `{"chat":"`+adaPN.String()+`","text":"Got it."}`); code != 200 || ans["id"] == nil {
				t.Fatalf("her answer during the burst: %d %v", code, ans)
			}
		}
	}
	n.chat(t, "B9")
	n.mu.Lock()
	var order []string
	for _, m := range n.in {
		if id, _ := m["id"].(string); strings.HasPrefix(id, "B") {
			order = append(order, id)
		}
	}
	n.mu.Unlock()
	if strings.Join(order, ",") != "B0,B1,B2,B3,B4,B5,B6,B7,B8,B9" {
		t.Errorf("given: %v, want each once in order", order)
	}
	seen := map[string]bool{}
	c.Expect(t, waitFor, "the ten receipts and her answer", func(x *waBinary.Node) bool {
		switch id, _ := x.Attrs["id"].(string); {
		case x.Tag == "receipt" && strings.HasPrefix(id, "B"):
			seen[id] = true
		case x.Tag == "message":
			seen["answer"] = true
		}
		return len(seen) == 11
	})
	t.Logf("ten messages and an answer in %v", time.Since(start).Round(time.Millisecond))
}

// TestAnAnswerAcrossAReconnectGoesOnce: her answer asked for while the connection is down (plan 1.6) waits for it,
// and goes once when it is back: never lost, never twice.
func TestAnAnswerAcrossAReconnectGoesOnce(t *testing.T) {
	srv, n, c, _, ada := withAda(t)
	c.Send(fromAda(t, ada, "M1", &waE2E.Message{Conversation: proto.String("are you there?")}))
	n.chat(t, "M1")
	c.Close()
	n.until(t, "waits", func(s map[string]any) bool { return s["state"] == "waiting" || s["state"] == "connecting" })
	code, ans := n.ui(t, "POST", "/chat/send", `{"chat":"`+adaPN.String()+`","text":"I am."}`)
	if code != 200 || ans["id"] == nil {
		t.Fatalf("her answer while down: %d %v", code, ans)
	}
	c2 := srv.Next(t, waitFor)
	c2.Send(waBinary.Node{Tag: "success", Attrs: waBinary.Attrs{"lid": ad(herLID, herDev), "t": "2"}})
	n.until(t, "connected again", func(s map[string]any) bool { return s["state"] == "connected" })
	sent := c2.Expect(t, waitFor, "her answer, once back", func(x *waBinary.Node) bool { return x.Tag == "message" && x.Attrs["id"] == ans["id"] })
	if got := ada.open(t, child(toOf(sent, ad(adaLID, 0)), "enc")); got.GetConversation() != "I am." {
		t.Errorf("her answer opened: %v", got)
	}
	c2.Never(t, 2*time.Second, "her answer again", func(x *waBinary.Node) bool { return x.Tag == "message" && x.Attrs["id"] == ans["id"] })
}

// TestTheOwnersNumberIsTheirsToGive: the person's own number, as typed on its card ("Your own number"), is her channel
// layer's owner: the chat of that number, which Ada's direct messages are given under (by her number, also when they
// come by LID). Never guessed: before it is given no owner is told; a number not a number is refused and changes
// nothing (CONTROL); empty is no one. Its state shows it masked. (nina-controller on s-d94b4fc0, 2026-12-18.)
func TestTheOwnersNumberIsTheirsToGive(t *testing.T) {
	_, n, c, _, ada := withAda(t)
	if n.has("chat_set", `"owner"`) {
		t.Fatalf("an owner told before one was given: %v", n.tell)
	}
	if code, m := n.ui(t, "POST", "/ui/owner", `{"phone":"+1000 0000-0002"}`); code != 200 {
		t.Fatalf("/ui/owner: %d %v", code, m)
	}
	own := `"owner":"` + adaPN.User + `@s.whatsapp.net"`
	if !n.has("chat_set", own) {
		t.Fatalf("the owner not told as Ada's number's chat: %v", n.tell)
	}
	if _, m := n.ui(t, "GET", "/ui/state", ""); m["owner"] != mask(adaPN.User) {
		t.Errorf("its state's owner: %v, want masked %q", m["owner"], mask(adaPN.User))
	}
	c.Send(fromAda(t, ada, "OW1", &waE2E.Message{Conversation: proto.String("book it")}))
	if g := n.chat(t, "OW1"); g["chat"] != adaPN.User+"@s.whatsapp.net" {
		t.Errorf("Ada's direct message under %v, not the owner's chat", g["chat"])
	}
	n.mu.Lock()
	told := len(n.tell)
	n.mu.Unlock()
	for _, bad := range []string{"call me", "12345", "+0049 151", "1234567890123456"} { // CONTROL
		if code, _ := n.ui(t, "POST", "/ui/owner", `{"phone":"`+bad+`"}`); code != 400 {
			t.Errorf("%q taken as a number", bad)
		}
	}
	n.mu.Lock()
	for _, l := range n.tell[told:] {
		if strings.HasPrefix(l, "chat_set ") && strings.Contains(l, `"owner"`) {
			t.Errorf("CONTROL: a refused number changed the owner: %s", l)
		}
	}
	n.mu.Unlock()
	if code, _ := n.ui(t, "POST", "/ui/owner", `{"phone":""}`); code != 200 || !n.has("chat_set", `"owner":""`) {
		t.Errorf("empty: no one, not told: %v", n.tell)
	}
	if _, m := n.ui(t, "GET", "/ui/state", ""); m["owner"] != nil {
		t.Errorf("its state's owner after empty: %v", m["owner"])
	}
}

func mask(n string) string { return strings.Repeat("•", len(n)-4) + n[len(n)-4:] }
