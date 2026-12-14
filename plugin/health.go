package plugin

import (
	"strings"
	"time"
)

// Its own self-check (nina-live wasmplug/ABI.md tell("plugin_health"), docs/design/plugin-health.md; the user,
// 2026-12-11: "the person, the director, everybody knows the state of the plugin", and 2026-12-14: "plugins should
// report their state"). Its link is its WhatsApp's:
//
//   - well: connected as the person's linked device;
//   - unset: no number linked yet, or the person unlinked it here: not set up, no news to them;
//   - unsigned: WhatsApp logged it out (the phone removed this device): to be linked again;
//   - refused: WhatsApp takes it no more as it is (this client outdated), or another program logged in as this device;
//   - unreachable: linked, and not connected for half a minute.

const (
	lostAfter  = 30 * time.Second
	fixLink    = "link her on her Settings, WhatsApp (a code or a QR from the phone's Linked devices)"
	fixConnect = "stop the other program, then press Connect on her Settings, WhatsApp; if it says outdated, update the plugin"
	fixReach   = "check her internet connection; she connects again by herself"
)

// judge: its link now, told when it changed (each tick).
func (p *Plugin) judge(now time.Time) {
	switch {
	case p.state == LoggedOut:
		p.lost, p.check.now = time.Time{}, health{"unsigned", p.why, fixLink}
	case !p.linked():
		p.lost, p.check.now = time.Time{}, health{"unset", "no WhatsApp number is linked", fixLink}
	case p.loggedIn && p.state == Connected:
		p.lost, p.check.now = time.Time{}, health{link: "well"}
	case p.stopped:
		p.check.now = health{"refused", p.why, fixConnect}
	case p.lost.IsZero():
		p.lost = now
	case now.Sub(p.lost) >= lostAfter && p.check.now.link != "unreachable": // its first reason kept: the next tries' differ
		why := p.why
		if why == "" {
			why = "WhatsApp does not answer"
		}
		p.check.now = health{"unreachable", why, fixReach}
	}
	p.check.tell(now, p.H.Tell, p.log)
}

// health is its link as Nina is told it (tell plugin_health): well, unset, unsigned, unreachable or refused ("" not
// known yet), why, and what the person does about it.
type health struct{ link, why, fix string }

// selfCheck is its link now, and as she was last told it.
type selfCheck struct {
	now, told    health
	after        time.Time // not told again before
	unsetRefused bool      // a Nina from before the value unset: she is told nothing of it
}

// tell tells Nina the link when it is not what she was last told. She is starting ("tell again"): at the next tick. A
// Nina from before plugin_health refuses it: logged once, asked again a minute on; of unset, not asked again at all.
func (c *selfCheck) tell(now time.Time, tell func(string, []byte) error, log func(string)) {
	if c.now.link == "" || c.now == c.told || now.Before(c.after) || c.now.link == "unset" && c.unsetRefused {
		return
	}
	err := tell("plugin_health", append(jfield(jfield(jfield([]byte{'{'}, "link", c.now.link), "why", c.now.why), "fix", c.now.fix), '}'))
	switch {
	case err == nil:
		c.told, c.after = c.now, time.Time{}
	case strings.Contains(err.Error(), "tell again"):
	case c.now.link == "unset":
		c.unsetRefused = true
		log("not set up, and she does not take that word yet (an older Nina): not told (" + err.Error() + ")")
	default:
		if c.after.IsZero() {
			log("its state not told (" + c.now.link + "): " + err.Error())
		}
		c.after = now.Add(time.Minute)
	}
}
