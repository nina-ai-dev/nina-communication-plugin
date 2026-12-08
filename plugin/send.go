// Portions derived from whatsmeow (go.mau.fi/whatsmeow, Copyright (c) 2021 Tulir Asokan, MPL-2.0; NOTICE):
// send.go (a message to a person's and its own devices, to a group with its sender key, the participant hash,
// padding), user.go (usync: devices, a number's LID), prekeys.go (bundles fetched, prekeys uploaded), group.go
// (a group's members), retry.go (a message sent again), presence.go (typing), cstoken.go — on Nina's Signal store.

package plugin

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

// job is one of her answers to send (/chat/send answers at once with its id; it goes when connected).
type job struct {
	id, chat, text, replyTo string
	at                      time.Time
}

// outgoing keeps a sent message a while, for a device that asks for it again.
type outgoing struct {
	id    string
	chat  JID
	doc   []byte // its Message's JSON
	group bool
}

const (
	maxJobs  = 32
	jobLimit = 10 * time.Minute
	devFresh = time.Hour
)

// Send queues her answer; its id is the message's.
func (p *Plugin) Send(chat, text, replyTo string) (string, error) {
	if !p.linked() {
		return "", errors.New("WhatsApp is not linked")
	}
	if _, ok := ParseJID(chat); !ok || !strings.Contains(chat, "@") {
		return "", errors.New("no such chat: " + chat)
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("nothing to send")
	}
	if len(p.jobs) >= maxJobs {
		return "", errors.New("too many messages waiting for WhatsApp")
	}
	j := &job{id: p.msgID(), chat: chat, text: text, replyTo: replyTo, at: p.H.Now()}
	p.jobs = append(p.jobs, j)
	p.runJobs()
	return j.id, nil
}

// runJobs sends the next waiting message (one at a time: each is a chain of requests).
func (p *Plugin) runJobs() {
	now := p.H.Now()
	for len(p.jobs) > 0 && now.Sub(p.jobs[0].at) > jobLimit {
		p.log("an answer dropped: not sent within " + jobLimit.String())
		p.jobs = p.jobs[1:]
	}
	if p.sending || len(p.jobs) == 0 || !p.loggedIn {
		return
	}
	j := p.jobs[0]
	p.sending = true
	p.sendJob(j, func(err string) {
		p.sending = false
		if err == "" || !strings.HasPrefix(err, "not connected") && !strings.Contains(err, "connection closed") {
			if err != "" {
				p.log("an answer not sent: " + err)
			}
			if len(p.jobs) > 0 && p.jobs[0] == j {
				p.jobs = p.jobs[1:]
			}
		}
		if p.loggedIn {
			p.runJobs()
		}
	})
}

// message is her text as a Message's JSON: quoting the message it answers when known.
func (p *Plugin) message(j *job, self bool) []byte {
	text := j.text
	if self {
		text = Prefix + text
	}
	var q *sent
	for i := len(p.recent) - 1; i >= 0 && j.replyTo != ""; i-- {
		if p.recent[i].id == j.replyTo && p.recent[i].chat == j.chat {
			q = &p.recent[i]
			break
		}
	}
	if q == nil {
		return append(jfield([]byte{'{'}, "conversation", text), '}')
	}
	b := jfield(append([]byte(nil), `{"extendedTextMessage":{`...), "text", text)
	b = append(jkey(b, "contextInfo"), '{')
	b = jfield(b, "stanzaID", q.id)
	b = jfield(b, "participant", q.sender)
	b = append(jkey(b, "quotedMessage"), '{')
	b = jfield(b, "conversation", q.text)
	return append(b, '}', '}', '}', '}')
}

func (p *Plugin) sendJob(j *job, done func(string)) {
	to, _ := ParseJID(j.chat)
	if to.IsGroup() {
		p.withGroup(to, func(g *group) {
			if g == nil {
				done("the group's members are not known")
				return
			}
			p.sendGroup(j.id, to, g, p.message(j, false), done)
		})
		return
	}
	to = to.NonAD()
	self := p.mine(to)
	doc := p.message(j, self)
	if self {
		to = p.me.NonAD()
	}
	p.lidFor(to, func(lid JID) {
		pn := JID{}
		if lid.User != "" && to.Server == SrvUser {
			pn, to = to, lid
		}
		p.sendDM(j.id, to, pn, doc, done)
	})
}

// lidFor finds a number's LID (its store, else usync); none: the zero JID.
func (p *Plugin) lidFor(pn JID, then func(JID)) {
	if pn.Server != SrvUser {
		then(JID{})
		return
	}
	if l := p.asLID(pn); l.Server == SrvLID {
		then(l)
		return
	}
	if p.mine(pn) && p.lid.User != "" {
		then(p.lid.NonAD())
		return
	}
	p.usync([]JID{pn}, "full", "background", []*Node{N("devices", "version", "2"), N("lid")}, func(list *Node, err string) {
		for _, u := range list.Children("user") {
			l, _ := ParseJID(u.Child("lid").Attr("val"))
			if j, ok := ParseJID(u.Attr("jid")); ok && l.User != "" {
				p.remember(j.NonAD(), l.NonAD())
			}
		}
		then(p.asLID(pn).NonAD())
	})
}

// usync is a user sync query: its list's users.
func (p *Plugin) usync(users []JID, mode, context string, query []*Node, then func(*Node, string)) {
	list := N("list")
	for _, u := range users {
		list.Add(N("user", "jid", u.NonAD().String()))
	}
	p.query("usync", "get", ServerJID, func(r *Node, err string) {
		if err != "" || r == nil {
			then(nil, "usync: "+err)
			return
		}
		then(r.Child("usync", "list"), "")
	}, N("usync", "sid", p.newID(), "mode", mode, "last", "true", "index", "0", "context", context).Add(
		N("query").Add(query...), list))
}

// devices are the users' devices (cached an hour; a devices notification forgets them).
func (p *Plugin) devicesOf(users []JID, then0 func([]JID, string)) {
	then := func(all []JID, err string) { // each device once (her own chat names her account twice)
		seen := map[JID]bool{}
		out := all[:0:0]
		for _, d := range all {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
		then0(out, err)
	}
	now := p.H.Now()
	var all, missing []JID
	asked := map[JID]bool{}
	for _, u := range users {
		if asked[u.NonAD()] {
			continue
		}
		asked[u.NonAD()] = true
		if d := p.devices[u.NonAD().String()]; d != nil && now.Sub(d.at) < devFresh {
			all = append(all, d.devs...)
		} else {
			missing = append(missing, u.NonAD())
		}
	}
	if len(missing) == 0 {
		then(all, "")
		return
	}
	p.usync(missing, "query", "message", []*Node{N("devices", "version", "2")}, func(list *Node, err string) {
		if err != "" {
			then(nil, err)
			return
		}
		if len(p.devices) > 512 {
			p.devices = map[string]*devList{}
		}
		for _, u := range list.Children("user") {
			user, ok := ParseJID(u.Attr("jid"))
			if !ok {
				continue
			}
			var devs []JID
			for _, d := range u.Child("devices", "device-list").Children("device") {
				id, err := strconv.Atoi(d.Attr("id"))
				if err != nil {
					continue
				}
				dj := JID{User: user.User, Device: uint16(id), Server: user.Server}
				if d.Attr("is_hosted") == "true" {
					dj.Server = SrvHosted
					if user.Server == SrvLID {
						dj.Server = SrvHLID
					}
				}
				devs = append(devs, dj)
			}
			p.devices[user.NonAD().String()] = &devList{devs: devs, at: now}
			all = append(all, devs...)
		}
		then(all, "")
	})
}

// ownDevice: the device is this one.
func (p *Plugin) ownDevice(d JID) bool {
	return d.Device == p.me.Device && (d.User == p.me.User && d.Server == SrvUser || d.User == p.lid.User && d.Server == SrvLID)
}

// pad is WhatsApp's padding (v2): 1 to 15 bytes, each their count.
func (p *Plugin) pad(b []byte) []byte {
	var r [1]byte
	p.H.Random(r[:])
	n := r[0] & 0xf
	if n == 0 {
		n = 0xf
	}
	out := make([]byte, len(b), len(b)+int(n))
	copy(out, b)
	for i := byte(0); i < n; i++ {
		out = append(out, n)
	}
	return out
}

// encryptFor seals a message for each device (its own devices get dsm when given): sessions begun from bundles
// fetched for devices it has none with. Devices that fail are left out (and logged).
func (p *Plugin) encryptFor(devs []JID, plain, dsm []byte, then func(parts []*Node, identity bool, err string)) {
	var parts []*Node
	identity := false
	var missing []JID
	try := func(d JID, final bool) bool {
		pl := plain
		if dsm != nil && (d.User == p.me.User || d.User == p.lid.User) {
			pl = dsm
		}
		addr := p.asLID(d).Signal()
		typ, k, err := p.H.SignalEncrypt(addr, p.pad(pl), p.buf[:])
		if err != nil {
			if !final && strings.Contains(err.Error(), "no session") {
				missing = append(missing, d)
			} else {
				p.log("not sealed for a device: " + err.Error())
			}
			return false
		}
		t := "msg"
		if typ == 3 {
			t, identity = "pkmsg", true
		}
		parts = append(parts, N("to", "jid", d.String()).Add(N("enc", "v", "2", "type", t).Raw(append([]byte(nil), p.buf[:k]...))))
		return true
	}
	for _, d := range devs {
		if !p.ownDevice(d) {
			try(d, false)
		}
	}
	if len(missing) == 0 {
		then(parts, identity, "")
		return
	}
	p.bundles(missing, func(err string) {
		if err != "" {
			p.log("prekeys not fetched: " + err)
		}
		for _, d := range missing {
			try(d, true)
		}
		then(parts, identity, "")
	})
}

// bundles fetches devices' prekey bundles and begins sessions with them.
func (p *Plugin) bundles(devs []JID, then func(string)) {
	key := N("key")
	for _, d := range devs {
		key.Add(N("user", "jid", d.String(), "reason", "identity"))
	}
	p.query("encrypt", "get", ServerJID, func(r *Node, err string) {
		if err != "" || r == nil {
			then(err)
			return
		}
		for _, u := range r.Child("list").Children("user") {
			d, ok := ParseJID(u.Attr("jid"))
			if !ok {
				continue
			}
			if err := p.bundle(p.asLID(d).Signal(), u); err != nil {
				p.log("a device's prekeys not taken: " + err.Error())
			}
		}
		then("")
	}, key)
}

// bundle begins a session from a prekey bundle node (whatsmeow's nodeToPreKeyBundle).
func (p *Plugin) bundle(addr string, u *Node) error {
	if u.Child("error") != nil {
		return errors.New("error " + u.Child("error").Attr("code"))
	}
	reg := u.Child("registration").Data()
	keys := u.Child("keys")
	if keys == nil {
		keys = u
	}
	ident, sk := keys.Child("identity").Data(), keys.Child("skey")
	if len(reg) != 4 || len(ident) != 32 || sk == nil {
		return errors.New("an incomplete bundle")
	}
	b := jint([]byte{'{'}, "reg", int64(reg[0])<<24|int64(reg[1])<<16|int64(reg[2])<<8|int64(reg[3]))
	b = jbytes(b, "identity", ident)
	b = append(jkey(b, "signed"), '{')
	b = jint(b, "id", id3(sk.Child("id").Data()))
	b = jbytes(b, "pub", sk.Child("value").Data())
	b = jbytes(b, "sig", sk.Child("signature").Data())
	b = append(b, '}')
	if k := keys.Child("key"); k != nil {
		b = append(jkey(b, "prekey"), '{')
		b = jint(b, "id", id3(k.Child("id").Data()))
		b = jbytes(b, "pub", k.Child("value").Data())
		b = append(b, '}')
	}
	b = append(b, '}')
	err := p.H.SignalBundle(addr, b)
	if err != nil && strings.HasPrefix(err.Error(), "untrusted:") {
		p.H.SignalForget(addr)
		err = p.H.SignalBundle(addr, b)
	}
	return err
}

func id3(b []byte) int64 {
	var v int64
	for _, c := range b {
		v = v<<8 | int64(c)
	}
	return v
}

// sendDM sends a message to a person (to: their LID, else number; pn: their number when to is a LID) and to its
// own other devices (as a DeviceSentMessage), as whatsmeow's sendDM.
func (p *Plugin) sendDM(id string, to, pn JID, doc []byte, done func(string)) {
	own := p.me
	if to.Server == SrvLID && p.lid.User != "" {
		own = p.lid
	}
	plain, err := p.pbEncode(tMessage, doc)
	if err != nil {
		done(err.Error())
		return
	}
	dsmDoc := jfield(append([]byte(nil), `{"deviceSentMessage":{`...), "destinationJID", to.String())
	dsmDoc = append(append(append(jkey(dsmDoc, "message"), doc...), '}'), '}')
	dsm, err := p.pbEncode(tMessage, dsmDoc)
	if err != nil {
		done(err.Error())
		return
	}
	p.devicesOf([]JID{to, own.NonAD()}, func(devs []JID, err string) {
		if err != "" {
			done(err)
			return
		}
		p.encryptFor(devs, plain, dsm, func(parts []*Node, identity bool, err string) {
			if len(parts) == 0 {
				done("no device of theirs to send to")
				return
			}
			n := N("message", "id", id, "type", "text", "to", to.String())
			if pn.User != "" {
				n.Set("peer_recipient_pn", pn.String())
			}
			n.Add(N("participants").Add(parts...))
			if identity {
				n.Add(N("device-identity").Raw(p.set.Account))
			}
			if tok := p.csToken(to); tok != nil {
				n.Add(N("cstoken").Raw(tok))
			}
			p.keepOutgoing(outgoing{id: id, chat: to, doc: doc})
			p.sendMessage(id, n, done)
		})
	})
}

// csToken: HMAC-SHA256 of the recipient's LID with the account's NCT salt (imported with the old store), or none.
func (p *Plugin) csToken(to JID) []byte {
	if to.Server != SrvLID || p.set.NCT == nil {
		return nil
	}
	var mac [32]byte
	p.H.HMAC(p.set.NCT, []byte(to.NonAD().String()), &mac)
	return mac[:]
}

// sendMessage sends a message node and waits for the server's ack.
func (p *Plugin) sendMessage(id string, n *Node, done func(string)) {
	if err := p.send(n); err != nil {
		done(err.Error())
		return
	}
	p.pending[id] = &iq{deadline: p.H.Now().Add(iqWait), done: func(r *Node, err string) {
		if err != "" {
			done("WhatsApp refused it: " + err)
			return
		}
		done("")
	}}
}

// sendGroup sends a message to a group with its sender key, the key itself to each member's device (whatsmeow's
// sendGroup).
func (p *Plugin) sendGroup(id string, to JID, g *group, doc []byte, done func(string)) {
	sender := p.lid
	if sender.User == "" {
		sender = p.me
	}
	k, err := p.H.SignalGroupKey(to.String(), sender.Signal(), p.buf[:])
	if err != nil {
		done(err.Error())
		return
	}
	skd := jfield(append([]byte(nil), `{"senderKeyDistributionMessage":{`...), "groupID", to.String())
	skd = append(jbytes(skd, "axolotlSenderKeyDistributionMessage", p.buf[:k]), '}', '}')
	skdPlain, err := p.pbEncode(tMessage, skd)
	if err != nil {
		done(err.Error())
		return
	}
	plain, err := p.pbEncode(tMessage, doc)
	if err != nil {
		done(err.Error())
		return
	}
	k, err = p.H.SignalGroupEncrypt(to.String(), sender.Signal(), p.pad(plain), p.buf[:])
	if err != nil {
		done(err.Error())
		return
	}
	sealed := append([]byte(nil), p.buf[:k]...)
	p.devicesOf(g.members, func(devs []JID, err string) {
		if err != "" {
			done(err)
			return
		}
		kept := devs[:0:0]
		for _, d := range devs {
			if d.Server != SrvHosted && d.Server != SrvHLID {
				kept = append(kept, d)
			}
		}
		p.encryptFor(kept, skdPlain, nil, func(parts []*Node, identity bool, err string) {
			n := N("message", "id", id, "type", "text", "to", to.String(), "phash", p.phash(kept))
			if g.addressing == "lid" {
				n.Set("addressing_mode", "lid")
			}
			if len(parts) > 0 {
				n.Add(N("participants").Add(parts...))
			}
			n.Add(N("enc", "v", "2", "type", "skmsg").Raw(sealed))
			if identity {
				n.Add(N("device-identity").Raw(p.set.Account))
			}
			p.keepOutgoing(outgoing{id: id, chat: to, doc: doc, group: true})
			p.sendMessage(id, n, done)
		})
	})
}

// phash is the participant list's hash (whatsmeow's participantListHashV2): "2:" and the base64 of the first six
// bytes of SHA-256 of the devices' AD strings, sorted and joined.
func (p *Plugin) phash(devs []JID) string {
	s := make([]string, len(devs))
	for i, d := range devs {
		s[i] = d.User + "." + strconv.Itoa(int(d.Agent)) + ":" + strconv.Itoa(int(d.Device)) + "@" + d.Server
	}
	sort.Strings(s)
	var h [32]byte
	p.H.SHA256([]byte(strings.Join(s, "")), &h)
	return "2:" + strings.TrimRight(b64(h[:6]), "=")
}

func (p *Plugin) keepOutgoing(o outgoing) {
	if len(p.sentLog) >= 32 {
		p.sentLog = append(p.sentLog[:0], p.sentLog[16:]...)
	}
	p.sentLog = append(p.sentLog, o)
}

// onRetry: a device could not decrypt one of hers: sent again to that device, sealed anew (whatsmeow's
// handleRetryReceipt), with its keys when the receipt carries them.
func (p *Plugin) onRetry(n *Node) {
	r := n.Child("retry")
	id := r.Attr("id")
	var o *outgoing
	for i := range p.sentLog {
		if p.sentLog[i].id == id {
			o = &p.sentLog[i]
		}
	}
	if o == nil {
		return
	}
	from, _ := ParseJID(n.Attr("from"))
	dev := from
	if o.group {
		dev, _ = ParseJID(n.Attr("participant"))
	}
	if dev.User == "" {
		return
	}
	doc := o.doc
	if o.group {
		sender := p.lid
		if sender.User == "" {
			sender = p.me
		}
		k, err := p.H.SignalGroupKey(o.chat.String(), sender.Signal(), p.buf[:])
		if err != nil {
			return
		}
		skd := jfield(append([]byte(nil), `{"senderKeyDistributionMessage":{`...), "groupID", o.chat.String())
		skd = append(jbytes(skd, "axolotlSenderKeyDistributionMessage", p.buf[:k]), '}', ',')
		doc = append(skd, doc[1:]...)
	} else if p.mine(dev) {
		d := jfield(append([]byte(nil), `{"deviceSentMessage":{`...), "destinationJID", o.chat.String())
		doc = append(append(append(jkey(d, "message"), doc...), '}'), '}')
	}
	plain, err := p.pbEncode(tMessage, doc)
	if err != nil {
		return
	}
	addr := p.asLID(dev).Signal()
	if n.Child("keys") != nil {
		if err := p.bundle(addr, n); err != nil {
			p.log("a retry's keys not taken: " + err.Error())
			return
		}
	}
	count := r.Attr("count")
	resend := func() {
		typ, k, err := p.H.SignalEncrypt(addr, p.pad(plain), p.buf[:])
		if err != nil {
			p.log("not sent again: " + err.Error())
			return
		}
		t := "msg"
		if typ == 3 {
			t = "pkmsg"
		}
		m := N("message", "to", n.Attr("from"), "type", "text", "id", id, "t", r.Attr("t"),
			"participant", n.Attr("participant"), "recipient", n.Attr("recipient"))
		if !o.group {
			m.Set("device_fanout", "false")
		}
		m.Add(N("enc", "v", "2", "type", t, "count", count).Raw(append([]byte(nil), p.buf[:k]...)))
		if typ == 3 {
			m.Add(N("device-identity").Raw(p.set.Account))
		}
		p.send(m)
	}
	if c, _ := strconv.Atoi(count); c >= 2 && n.Child("keys") == nil {
		p.H.SignalForget(addr)
		p.bundles([]JID{dev}, func(string) { resend() })
		return
	}
	resend()
}

// Typing shows her typing in a chat.
func (p *Plugin) Typing(chat string) error {
	to, ok := ParseJID(chat)
	if !ok || !p.loggedIn {
		return errors.New("not connected")
	}
	return p.send(N("chatstate", "to", to.String()).Add(N("composing")))
}

// withGroup gives a group's members and name (cached an hour; a change forgets it); nil when not known.
func (p *Plugin) withGroup(jid JID, then func(*group)) {
	if g := p.groups[jid.String()]; g != nil && p.H.Now().Sub(g.at) < devFresh {
		then(g)
		return
	}
	p.query("w:g2", "get", jid.String(), func(r *Node, err string) {
		if err != "" || r == nil {
			then(nil)
			return
		}
		g := p.groupOf(r.Child("group"))
		then(g)
	}, N("query", "request", "interactive"))
}

// loadGroups reads the groups it is in (their names: her settings name the groups shown).
func (p *Plugin) loadGroups() {
	p.query("w:g2", "get", "@"+SrvGroup, func(r *Node, err string) {
		if err != "" || r == nil {
			p.log("its groups not read: " + err)
			p.groupsEvent("its groups not read: " + err)
			return
		}
		for _, g := range r.Child("groups").Children("group") {
			p.groupOf(g)
		}
		p.groupsRead()
	}, N("participating").Add(N("participants"), N("description")))
}

// groupOf reads a group node into the cache (its members' LIDs remembered).
func (p *Plugin) groupOf(n *Node) *group {
	if n == nil || n.Attr("id") == "" {
		return nil
	}
	jid := JID{User: n.Attr("id"), Server: SrvGroup}
	if j, ok := ParseJID(n.Attr("id")); ok && j.Server == SrvGroup {
		jid = j
	}
	g := &group{name: n.Attr("subject"), addressing: n.Attr("addressing_mode"), at: p.H.Now()}
	for _, m := range n.Children("participant") {
		j, ok := ParseJID(m.Attr("jid"))
		if !ok {
			continue
		}
		g.members = append(g.members, j.NonAD())
		if j.Server == SrvLID {
			if pn, ok := ParseJID(m.Attr("phone_number")); ok {
				p.remember(pn.NonAD(), j.NonAD())
			}
		} else if l, ok := ParseJID(m.Attr("lid")); ok {
			p.remember(j.NonAD(), l.NonAD())
		}
	}
	if len(p.groups) > 256 {
		p.groups = map[string]*group{}
	}
	p.groups[jid.String()] = g
	return g
}
