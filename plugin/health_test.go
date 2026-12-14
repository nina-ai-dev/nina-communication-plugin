package plugin

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// healthHost: a Nina who hears its link only; starting, or an older one, when refuse is set.
type healthHost struct {
	Host
	told, logs []string
	refuse     string
}

func (h *healthHost) Tell(action string, arg []byte) error {
	if h.refuse != "" {
		return errors.New(h.refuse)
	}
	h.told = append(h.told, action+" "+string(arg))
	return nil
}
func (h *healthHost) Log(l string) { h.logs = append(h.logs, l) }

// links: what she was told of its link, in order.
func links(told []string) (out []string) {
	for _, l := range told {
		if b, ok := strings.CutPrefix(l, "plugin_health "); ok {
			var h struct{ Link, Why, Fix string }
			if json.Unmarshal([]byte(b), &h) != nil || h.Link != "well" && (h.Why == "" || h.Fix == "") {
				h.Link = "BAD " + b
			}
			out = append(out, h.Link)
		}
	}
	return
}

// Its link through a number's life: none linked, linked and connecting (nothing said), connected, the connection lost
// (said after half a minute, once, whatever the next tries say), back, replaced by another program, logged out.
func TestItsLinkIsToldWhenItChanges(t *testing.T) {
	h := &healthHost{refuse: "she is starting: tell again"}
	p := &Plugin{H: h, state: Unlinked}
	now := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	want := func(after time.Duration, w string) {
		t.Helper()
		now = now.Add(after)
		p.judge(now)
		if got := strings.Join(links(h.told), " "); got != w {
			t.Fatalf("told %q, want %q", got, w)
		}
	}
	want(0, "")
	h.refuse = ""
	want(time.Second, "unset")
	want(time.Hour, "unset")
	p.me, p.state = JID{User: "100000000001"}, Connecting
	want(time.Second, "unset")
	p.loggedIn, p.state = true, Connected
	want(time.Second, "unset well")
	p.loggedIn, p.state, p.why = false, Waiting, "the network"
	want(time.Second, "unset well")
	want(29*time.Second, "unset well")
	want(time.Second, "unset well unreachable")
	p.why = "another reason"
	want(time.Minute, "unset well unreachable")
	p.loggedIn, p.state, p.why = true, Connected, ""
	want(time.Second, "unset well unreachable well")
	p.loggedIn, p.state, p.why, p.stopped = false, Waiting, "another program logged in", true
	want(time.Second, "unset well unreachable well refused")
	p.me, p.state, p.why, p.stopped = JID{}, LoggedOut, "the phone removed it", false
	want(time.Second, "unset well unreachable well refused unsigned")
}

// A Nina from before the value unset is told nothing of it and not asked again; of another state, again a minute on.
func TestAnOlderNinaIsNotAskedForEver(t *testing.T) {
	h := &healthHost{refuse: "unknown action"}
	p := &Plugin{H: h, state: Unlinked}
	now := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		p.judge(now.Add(time.Duration(i) * time.Minute))
	}
	if len(h.logs) != 1 {
		t.Fatalf("logged %q", h.logs)
	}
	p.me, p.loggedIn, p.state = JID{User: "100000000001"}, true, Connected
	now = now.Add(time.Hour)
	p.judge(now)
	h.refuse = ""
	if p.judge(now.Add(time.Second)); len(h.told) != 0 {
		t.Fatal("asked again at once")
	}
	if p.judge(now.Add(time.Minute)); strings.Join(links(h.told), " ") != "well" {
		t.Fatalf("told %q", h.told)
	}
}
