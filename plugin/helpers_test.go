package plugin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

// Its hand JSON reads what encoding/json writes, and writes what it reads (strings with escapes, nesting, numbers).
func TestItsJSON(t *testing.T) {
	doc := map[string]any{"a": "x\"y\\z\né\U0001F600", "b": []any{1.5, true, nil, map[string]any{"c": "d"}}, "e": -12}
	b, _ := json.Marshal(doc)
	j := ParseJSON(b)
	if j == nil || j.Get("a").Str() != doc["a"] || j.At("b").Len() != 4 || j.At("b").Vals[3].Get("c").Str() != "d" || j.Get("e").Int() != -12 {
		t.Fatalf("read: %+v", j)
	}
	w := append(jfield(jint([]byte{'{'}, "n", 3), "s", "q\"\x01\té"), '}')
	var back map[string]any
	if err := json.Unmarshal(w, &back); err != nil || back["s"] != "q\"\x01\té" || back["n"] != 3.0 {
		t.Errorf("written: %s %v", w, err)
	}
	for _, bad := range []string{"", "{", `{"a":}`, `[1,]`, `"abc`, `{"a":1}x`} {
		if ParseJSON([]byte(bad)) != nil {
			t.Errorf("read %q", bad)
		}
	}
}

// Its base64 is the standard one (and reads URL base64 and no padding).
func TestItsBase64(t *testing.T) {
	for n := 0; n < 40; n++ {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i*37 + n)
		}
		if got, want := b64(b), base64.StdEncoding.EncodeToString(b); got != want {
			t.Fatalf("%d: %s, not %s", n, got, want)
		}
		if got, ok := b64dec(base64.RawURLEncoding.EncodeToString(b)); !ok || !bytes.Equal(got, b) {
			t.Fatalf("%d: decoded %x", n, got)
		}
	}
	if _, ok := b64dec("a$"); ok {
		t.Error("read a$")
	}
}

// Its JIDs are whatsmeow's: their text, a device's Signal address.
func TestItsJIDs(t *testing.T) {
	for _, s := range []string{"100000000001@s.whatsapp.net", "100000000001:7@s.whatsapp.net", "200000000001:7@lid",
		"120300000000000001@g.us", "200000000001.2:3@hosted.lid", "100000000001:9@hosted"} {
		want, err := types.ParseJID(s)
		j, ok := ParseJID(s)
		if err != nil || !ok || j.String() != want.String() {
			t.Errorf("%s: %v %v", s, j, err)
			continue
		}
		if want.Server != types.GroupServer && j.Signal() != want.SignalAddress().String() {
			t.Errorf("%s: its address %s, whatsmeow's %s", s, j.Signal(), want.SignalAddress())
		}
	}
	if j, ok := ParseJID("@s.whatsapp.net"); !ok || j.String() != ServerJID {
		t.Errorf("the server: %v", j)
	}
}

// A node's JSON form both ways (children, bytes, text).
func TestItsNodes(t *testing.T) {
	n := N("iq", "id", "1", "type", "get", "empty", "").Add(N("count"), N("raw").Raw([]byte{0, 1, 2}), N("txt").Say("hi"))
	back := ParseNode(n.JSON(nil))
	if back == nil || back.Attr("type") != "get" || back.Has("empty") || !bytes.Equal(back.Child("raw").Data(), []byte{0, 1, 2}) ||
		string(back.Child("txt").Data()) != "hi" || back.Child("count") == nil {
		t.Errorf("%s", n.JSON(nil))
	}
}

// A linking code: 8 characters of WhatsApp's alphabet; a number masked to its last four digits; durations as the
// old config gave them; the chats kept.
func TestItsSmallParts(t *testing.T) {
	c := base32([]byte{0xff, 0x00, 0x12, 0x34, 0x56})
	if len(c) != 8 || strings.Trim(c, linkingAlphabet) != "" {
		t.Errorf("code %q", c)
	}
	if m := mask("100000000001"); m != "••••••••0001" {
		t.Errorf("mask %q", m)
	}
	for in, want := range map[string]int64{`"30s"`: 30, `"2m"`: 120, `"1h"`: 3600, `45`: 45, `"x"`: 0} {
		if got := seconds(ParseJSON([]byte(in))); got != want {
			t.Errorf("seconds %s: %d", in, got)
		}
	}
	if clip("aé", 2) != "a" {
		t.Error("clip cuts a rune")
	}
}

// TestItsAccountsName: the name her messages carry: the whole name its own messages gave, else linking's, else the
// first name learnt before the whole one was kept (a device upgraded with no push name: lib on 165, 2026-12-18);
// none: "" (CONTROL: never a guess).
func TestItsAccountsName(t *testing.T) {
	p := &Plugin{}
	if got := p.accountName(); got != "" {
		t.Errorf("nothing known: %q", got)
	}
	p.set.Owner = "Vlad"
	if got := p.accountName(); got != "Vlad" {
		t.Errorf("only the first name: %q", got)
	}
	p.set.PushName = "Vlad N"
	if got := p.accountName(); got != "Vlad N" {
		t.Errorf("linking's name: %q", got)
	}
	p.set.OwnerName = "Vlad Noviy"
	if got := p.accountName(); got != "Vlad Noviy" {
		t.Errorf("its own messages' name: %q", got)
	}
}
