// Portions derived from whatsmeow (go.mau.fi/whatsmeow, Copyright (c) 2021 Tulir Asokan, MPL-2.0; NOTICE):
// message.go (a message's source, its decryption, its padding, sender keys, history sync's receipt), receipt.go,
// retry.go (asking a sender to send again), notification.go — on Nina's Signal store (signal_*).

package plugin

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// source is who sent a message, where (whatsmeow's MessageSource).
type source struct {
	chat, sender, senderAlt JID
	group, fromMe, peer     bool
	id, notify              string
	at                      int64
}

func (p *Plugin) parseSource(n *Node) (source, bool) {
	s := source{id: n.Attr("id"), notify: n.Attr("notify"), peer: n.Attr("category") == "peer"}
	s.at, _ = strconv.ParseInt(n.Attr("t"), 10, 64)
	from, ok := ParseJID(n.Attr("from"))
	if !ok || s.id == "" {
		return s, false
	}
	opt := func(k string) JID { j, _ := ParseJID(n.Attr(k)); return j }
	switch {
	case from.Server == SrvGroup || from.Server == SrvBcast:
		s.group, s.chat = true, from
		s.sender = opt("participant")
		if s.sender.User == "" {
			return s, false
		}
		s.senderAlt = opt("participant_pn")
		if s.senderAlt.User == "" && n.Attr("addressing_mode") != "lid" {
			s.senderAlt = opt("participant_lid")
		}
		s.fromMe = p.mine(s.sender)
	case from.Server == SrvNews:
		return s, false
	case p.mine(from):
		if from.Server == SrvHosted {
			from.Server = SrvUser
		} else if from.Server == SrvHLID {
			from.Server = SrvLID
		}
		s.fromMe, s.sender = true, from
		s.chat = from.NonAD()
		if r, ok := ParseJID(n.Attr("recipient")); ok && n.Attr("recipient") != "" {
			s.chat = r
		}
	case from.Server == SrvBot:
		s.sender, s.chat = from, from
	default:
		if from.Server == SrvHosted {
			from.Server = SrvUser
		} else if from.Server == SrvHLID {
			from.Server = SrvLID
		}
		s.chat, s.sender = from.NonAD(), from
		if from.Server == SrvLID {
			s.senderAlt = opt("sender_pn")
		} else {
			s.senderAlt = opt("sender_lid")
		}
	}
	if s.senderAlt.User != "" && s.senderAlt.Device == 0 {
		s.senderAlt.Device = s.sender.Device
	}
	return s, true
}

// onMessage: a message decrypted, its sender keys kept, its content told to her channel layer; a receipt, or (not
// decrypted) a request to send it again.
func (p *Plugin) onMessage(now time.Time, n *Node) {
	if !p.linked() {
		p.ack(n)
		return
	}
	src, ok := p.parseSource(n)
	if !ok {
		p.log("a message from a source it does not read: acknowledged")
		p.ack(n)
		return
	}
	encs := n.Children("enc")
	told := p.toldN
	defer func() { p.msgLog(src, encs, told) }()
	if len(encs) == 0 {
		p.ack(n) // unavailable (a view-once, or for the phone to send): nothing to read
		return
	}
	// who it is encrypted as: a number's LID when known (whatsmeow's senderEncryptionJID)
	encID := src.sender
	if src.sender.Server == SrvUser {
		if src.senderAlt.Server == SrvLID {
			encID = src.senderAlt
		} else if l := p.asLID(src.sender); l.Server == SrvLID {
			encID, src.senderAlt = l, l
		}
	}
	switch {
	case src.sender.Server == SrvUser && src.senderAlt.Server == SrvLID:
		p.remember(src.sender.NonAD(), src.senderAlt.NonAD())
	case src.sender.Server == SrvLID && src.senderAlt.Server == SrvUser:
		p.remember(src.senderAlt.NonAD(), src.sender.NonAD())
	}
	recognized, protoFailed := false, false
	for _, enc := range encs {
		typ := enc.Attr("type")
		var plain []byte
		var err string
		switch {
		case typ == "pkmsg" || typ == "msg":
			plain, err = p.decryptDM(encID.Signal(), typ, enc.Data())
		case src.group && typ == "skmsg":
			k, e := p.H.SignalGroupDecrypt(src.chat.String(), encID.Signal(), enc.Data(), p.buf[:])
			if e != nil {
				err = e.Error()
			} else {
				plain = append([]byte(nil), p.buf[:k]...)
			}
		default:
			continue
		}
		recognized = true
		if strings.Contains(err, "old counter") {
			continue // a message already read
		}
		if err != "" {
			p.log("a message not decrypted (" + typ + "): " + err)
			p.retryReceipt(n, src)
			p.ack(n)
			return
		}
		if enc.Attr("v") == "3" {
			continue // Armadillo (Messenger's form): not WhatsApp's chats
		}
		if len(plain) == 0 || int(plain[len(plain)-1]) > len(plain) {
			protoFailed = true
			continue
		}
		plain = plain[:len(plain)-int(plain[len(plain)-1])]
		msg, e := p.decode(tMessage, plain)
		if e != nil {
			protoFailed = true
			continue
		}
		protoFailed = false
		p.handleMessage(now, src, encID, msg)
	}
	delete(p.retries, src.id)
	if !recognized || protoFailed {
		p.ack(n)
		return
	}
	r := N("receipt", "id", src.id, "to", n.Attr("from"), "recipient", n.Attr("recipient"), "participant", n.Attr("participant"))
	if src.fromMe {
		r.Set("type", "sender")
		if src.peer {
			r.Set("type", "peer_msg")
		}
	}
	p.send(r)
}

// decryptDM opens a device's message; its identity changed: forgotten and taken (as whatsmeow does).
func (p *Plugin) decryptDM(addr, typ string, sealed []byte) ([]byte, string) {
	t := 2
	if typ == "pkmsg" {
		t = 3
	}
	k, err := p.H.SignalDecrypt(addr, t, sealed, p.buf[:])
	if err != nil && strings.HasPrefix(err.Error(), "untrusted:") {
		p.log("a contact's identity changed: taken")
		p.H.SignalForget(addr)
		k, err = p.H.SignalDecrypt(addr, t, sealed, p.buf[:])
	}
	if err != nil {
		return nil, err.Error()
	}
	return append([]byte(nil), p.buf[:k]...), ""
}

// retryReceipt asks the sender to send it again (at most 5 times), with its keys after the first (whatsmeow's
// sendRetryReceipt).
func (p *Plugin) retryReceipt(n *Node, src source) {
	count := p.retries[src.id] + 1
	if c, _ := strconv.Atoi(n.Child("enc").Attr("count")); count == 1 && c > 0 {
		count = c + 1
	}
	if len(p.retries) > 256 {
		p.retries = map[string]int{}
	}
	p.retries[src.id] = count
	if count >= 5 {
		return
	}
	var id [36]byte
	if p.H.SignalIdentity(&id) != nil {
		return
	}
	r := N("receipt", "id", src.id, "to", n.Attr("from"), "recipient", n.Attr("recipient"),
		"participant", n.Attr("participant"), "type", "retry")
	if src.peer && src.fromMe {
		r.Set("category", "peer")
	}
	r.Add(N("retry", "count", strconv.Itoa(count), "id", src.id, "t", n.Attr("t"), "v", "1"),
		N("registration").Raw(id[32:36]))
	if count > 1 && len(p.set.Account) > 0 {
		k, err := p.H.SignalPrekeys(1, p.buf2[:])
		if err == nil {
			pk := ParseJSON(p.buf2[:k])
			one, sg := pk.Get("prekeys"), pk.Get("signed")
			keys := N("keys").Add(N("type").Raw([]byte{5}), N("identity").Raw(id[:32]))
			if one.Len() > 0 {
				keys.Add(keyNode("key", one.Vals[0].Get("id").Int(), one.Vals[0].Get("pub").Bytes(), nil))
			}
			keys.Add(keyNode("skey", sg.Get("id").Int(), sg.Get("pub").Bytes(), sg.Get("sig").Bytes()),
				N("device-identity").Raw(p.set.Account))
			r.Add(keys)
		}
	}
	p.send(r)
}

// keyNode is a prekey as WhatsApp's nodes carry it (whatsmeow's preKeyToNode): a 3-byte id, the key, a signature.
func keyNode(tag string, id int64, pub, sig []byte) *Node {
	k := N(tag).Add(N("id").Raw([]byte{byte(id >> 16), byte(id >> 8), byte(id)}), N("value").Raw(pub))
	if sig != nil {
		k.Add(N("signature").Raw(sig))
	}
	return k
}

// handleMessage reads a decrypted message: its sender key kept, history sync acknowledged, its content told.
func (p *Plugin) handleMessage(now time.Time, src source, encID JID, msg *J) {
	if skdm := msg.Get("senderKeyDistributionMessage"); skdm.Exists() && src.group {
		if err := p.H.SignalGroupProcess(src.chat.String(), encID.Signal(), skdm.Get("axolotlSenderKeyDistributionMessage").Bytes()); err != nil {
			p.log("a group's sender key not kept: " + err.Error())
		}
	}
	if dsm := msg.Get("deviceSentMessage"); dsm.Exists() && src.fromMe {
		if d, ok := ParseJID(dsm.Get("destinationJID").Str()); ok {
			src.chat = d
		}
		msg = dsm.Get("message")
	}
	p.keys0 = strings.Join(msg.Keys, ",") // its fields' names (never their values): its line in her log
	if pm := msg.Get("protocolMessage"); pm.Exists() {
		if pm.Get("historySyncNotification").Exists() && src.fromMe {
			// history is not read (her channel keeps what comes from now on): acknowledged, as whatsmeow does
			p.send(N("receipt", "id", src.id, "type", "hist_sync", "to", p.me.NonAD().String()))
		}
		return
	}
	for i := 0; i < 4; i++ { // the wrappers a message may come in
		w := msg.Get("ephemeralMessage")
		for _, k := range []string{"viewOnceMessage", "viewOnceMessageV2", "viewOnceMessageV2Extension", "documentWithCaptionMessage"} {
			if !w.Exists() {
				w = msg.Get(k)
			}
		}
		if !w.Exists() {
			break
		}
		msg = w.Get("message")
	}
	text, typ, ctx := "", "", null
	switch {
	case msg.Get("conversation").Exists():
		text, typ = msg.Get("conversation").Str(), "text"
	case msg.Get("extendedTextMessage").Exists():
		m := msg.Get("extendedTextMessage")
		text, typ, ctx = m.Get("text").Str(), "text", m.Get("contextInfo")
	case msg.Get("imageMessage").Exists():
		m := msg.Get("imageMessage")
		text, typ, ctx = m.Get("caption").Str(), "image", m.Get("contextInfo")
	case msg.Get("videoMessage").Exists():
		m := msg.Get("videoMessage")
		text, typ, ctx = m.Get("caption").Str(), "video", m.Get("contextInfo")
	case msg.Get("audioMessage").Exists():
		typ, ctx = "voice", msg.At("audioMessage.contextInfo")
	case msg.Get("documentMessage").Exists():
		m := msg.Get("documentMessage")
		text, typ, ctx = m.Get("caption").Str(), "document", m.Get("contextInfo")
		if text == "" {
			text = m.Get("fileName").Str()
		}
		if text == "" {
			text = m.Get("title").Str()
		}
	case msg.Get("stickerMessage").Exists():
		typ, ctx = "sticker", msg.At("stickerMessage.contextInfo")
	default:
		return // a reaction, an edit, a key alone: not a message of the chat
	}
	self := src.fromMe && !src.group && p.mine(src.chat)
	if self && strings.HasPrefix(text, Prefix) {
		return // her own answer in the person's own chat
	}
	m := chatMsg{src: src, text: text, typ: typ, self: self}
	if ctx.Exists() {
		m.replyTo = ctx.Get("stanzaID").Str() // whether it quotes one of her answers is her channel layer's to say (her
		// store has their ids): on the person's own number, a reply to the person is not one to her (2026-12-09)
		for _, j := range ctx.Get("mentionedJID").Vals {
			if q, ok := ParseJID(j.Str()); ok && p.mine(q) {
				m.mentionsHer = true
			}
		}
	}
	if src.fromMe {
		p.learnOwner(src.notify)
	}
	p.keepRecent(src, text)
	p.named(src)
	if src.group {
		p.withGroup(src.chat, func(g *group) {
			if g != nil {
				m.chatName = g.name
			}
			p.tell(m)
		})
		return
	}
	p.tell(m)
}

// Prefix marks her answers in the person's own chat, where both appear as theirs.
const Prefix = "Nina: "

type chatMsg struct {
	src                                   source
	text, typ, replyTo, chatName          string
	self, replyToHer, mentionsHer, forced bool
}

// chatID is a chat's id on her channel layer: a group's JID, a person's number (else LID) without device.
func (p *Plugin) chatID(j JID) string {
	if j.IsGroup() {
		return j.String()
	}
	return p.asPN(j.NonAD()).String()
}

// tell gives a message to her channel layer (chat_in).
func (p *Plugin) tell(m chatMsg) {
	s := m.src
	name := m.chatName
	kind := "direct"
	if s.group {
		kind = "group"
		if name == "" {
			name = s.chat.User
		}
	} else if m.self {
		name = "self"
	} else if !s.fromMe {
		name = s.notify
	}
	if name == "" {
		name = p.asPN(s.chat).User
	}
	from := s.notify // the sender's own name; the number's own words (the person's, on their number): theirs, else "you"
	if s.fromMe && from == "" {
		from = p.set.PushName
		if from == "" {
			from = "you"
		}
	}
	b := append(p.out[:0], '{')
	b = jfield(b, "chat", p.chatID(s.chat))
	b = jfield(b, "chat_name", clip(name, 256))
	b = jfield(b, "kind", kind)
	b = jfield(b, "id", s.id)
	b = jfield(b, "sender", p.chatID(s.sender))
	b = jfield(b, "from", clip(from, 256))
	b = jfield(b, "text", clip(m.text, 32<<10))
	b = jfield(b, "type", m.typ)
	b = jint(b, "at", s.at)
	if m.replyTo != "" && len(m.replyTo) <= 128 {
		b = jfield(b, "reply_to", m.replyTo)
	}
	if m.replyToHer {
		b = jbool(b, "reply_to_her", true)
	}
	if m.mentionsHer {
		b = jbool(b, "mentions_her", true)
	}
	if s.sender.Server == SrvBot {
		b = jbool(b, "bot", true)
	}
	if s.fromMe && !m.self {
		b = jbool(b, "me", true) // the number's own words elsewhere (its phone): kept, never answered
	}
	if m.self {
		b = jbool(b, "self", true) // the number's chat with itself (her channel layer answers it as any direct chat)
	}
	b = append(b, '}')
	p.out = b
	k, err := p.H.ChatIn(b, p.word[:])
	if err != nil {
		p.log("a message not given to her: " + err.Error())
		return
	}
	p.toldN++
	if k > 0 {
		p.word0 = string(p.word[:k])
	}
}

// clip cuts text to n bytes, at a rune's start.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n]
}

// keepRecent keeps the last messages, to quote one in her answer.
// named keeps the name a person writes under (their push name), for her book of the members of her groups
// (/chat/members). In memory only, bounded; never its own account's.
func (p *Plugin) named(src source) {
	n := strings.TrimSpace(src.notify)
	if src.fromMe || n == "" || src.sender.User == "" || p.mine(src.sender) {
		return
	}
	if p.names == nil || len(p.names) >= 1024 {
		p.names = map[string]string{}
	}
	p.names[p.chatID(src.sender)] = clip(n, 256)
}

func (p *Plugin) keepRecent(src source, text string) {
	if len(p.recent) >= 64 {
		p.recent = append(p.recent[:0], p.recent[32:]...)
	}
	p.recent = append(p.recent, sent{chat: p.chatID(src.chat), id: src.id, sender: src.sender.NonAD().String(), text: clip(text, 1024)})
}

// onReceipt: acknowledged; a device asking for one of hers again gets it (retry).
func (p *Plugin) onReceipt(n *Node) {
	if n.Attr("type") == "retry" {
		p.onRetry(n)
	}
	p.ack(n)
}

// onNotification: acknowledged; prekeys topped up, a link by code's next step, caches of what changed forgotten.
func (p *Plugin) onNotification(now time.Time, n *Node) {
	p.ack(n)
	from, _ := ParseJID(n.Attr("from"))
	switch n.Attr("type") {
	case "encrypt":
		if c := n.Child("count"); c != nil {
			if v, _ := strconv.Atoi(c.Attr("value")); v < minPrekeys {
				p.uploadPrekeys(false)
			}
		}
		if n.Child("identity") != nil && from.User != "" {
			for _, d := range p.devices[from.NonAD().String()].list() {
				p.H.SignalForget(p.asLID(d).Signal())
			}
			p.H.SignalForget(p.asLID(from.NonAD()).Signal())
			delete(p.devices, from.NonAD().String())
		}
	case "link_code_companion_reg":
		if err := p.onCodeNotification(n); err != nil {
			p.log("link by code: " + err.Error())
		}
	case "w:gp2":
		delete(p.groups, from.String())
	case "devices":
		delete(p.devices, from.NonAD().String())
		delete(p.devices, p.asLID(from.NonAD()).String())
		delete(p.devices, p.asPN(from.NonAD()).String())
	}
}

func (d *devList) list() []JID {
	if d == nil {
		return nil
	}
	return d.devs
}

// msgLog: each message's line in her log (its kind, its encryptions, what became of it; never its words or who):
// what a message that got no answer met (the maintainer's Pixel, 2026-12-09: messages sent, nothing in her log).
func (p *Plugin) msgLog(src source, encs []*Node, told int) {
	kind := "a direct"
	switch {
	case src.group:
		kind = "a group"
	case src.fromMe:
		kind = "the number's own"
	}
	var types []string
	for _, e := range encs {
		types = append(types, e.Attr("type"))
	}
	what := "nothing for her in it (" + p.keys0 + ")"
	switch {
	case len(encs) == 0:
		what = "nothing to read (for the phone)"
	case p.toldN > told:
		what = "given to her"
		if p.word0 != "" {
			what += ": " + p.word0
		}
	}
	p.word0, p.keys0 = "", ""
	p.log(kind + " message (" + strings.Join(types, ",") + "): " + what)
}

// learnOwner keeps the account's first name, from the name its own messages carry, and makes it the one word that
// addresses her in a group (her channel layer's names): the maintainer, 2026-12-09: she answers only the name of the
// account she is on ("Mara" on his number, as his secretary; "Nina" on hers), never a fixed "nina", so two Ninas in
// one group do not both answer.
// The whole name is the account's own on WhatsApp ("Nina Pero TM"): the name her messages there carry, whoever stands
// in for her (the user, 2026-12-18: a persona never renames the account).
func (p *Plugin) learnOwner(notify string) {
	full := strings.TrimSpace(notify)
	first := full
	if i := strings.IndexFunc(first, unicode.IsSpace); i > 0 {
		first = first[:i]
	}
	if len(first) < 2 || first == p.set.Owner && full == p.set.OwnerName {
		return
	}
	p.set.Owner, p.set.OwnerName = first, full
	p.save()
	p.tellNames()
}

// accountName: the account's own name: as its own messages carry it, else as linking gave it, else its first name
// as learnt before the whole one was kept (a device linked or upgraded before 1a837c0: lib on 165, 2026-12-18, no
// push name, "Vlad" known); "" none yet.
func (p *Plugin) accountName() string {
	switch {
	case p.set.OwnerName != "":
		return p.set.OwnerName
	case p.set.PushName != "":
		return p.set.PushName
	}
	return p.set.Owner
}

// setOwner keeps the person's own number as they gave it (digits, its country code first; spaces, dashes, brackets
// and a leading + or 00 dropped; "" no one) and tells her channel layer its chat (their number's), never a guess.
func (p *Plugin) setOwner(phone string) error {
	d := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '(', ')', '.', '+':
			return -1
		}
		return r
	}, strings.TrimSpace(phone))
	d = strings.TrimPrefix(d, "00")
	if d != "" && (len(d) < 7 || len(d) > 15 || strings.Trim(d, "0123456789") != "" || d[0] == '0') {
		return errors.New("not a number: its country code and number, as +49 151 …")
	}
	p.set.OwnerPhone = d
	p.save()
	p.tellOwner()
	p.event()
	return nil
}

// tellOwner: her channel layer's owner, the chat of the person's own number ("" no one); its LID learnt, so their
// messages by LID are by their number (chatID).
func (p *Plugin) tellOwner() {
	id := ""
	if p.set.OwnerPhone != "" {
		pn := JID{User: p.set.OwnerPhone, Server: SrvUser}
		id = pn.String()
		if p.loggedIn {
			p.lidFor(pn, func(JID) {})
		}
	}
	b := append(jfield(append([]byte(nil), `{"channel":"whatsapp"`...), "owner", id), '}')
	if err := p.H.Tell("chat_set", b); err != nil {
		p.log("the owner not given to her: " + err.Error())
	}
}

// tellNames: the account's first name, her channel layer's word for her in a group, and its whole name, the one her
// messages carry (sent at each connect too).
func (p *Plugin) tellNames() {
	name := p.accountName()
	if p.set.Owner == "" && name == "" {
		return
	}
	b := append([]byte(nil), `{"channel":"whatsapp"`...)
	if p.set.Owner != "" {
		b = jfield(b, "names", p.set.Owner)
	}
	if name != "" {
		b = jfield(b, "account", name)
	}
	b = append(b, '}')
	if err := p.H.Tell("chat_set", b); err != nil {
		p.log("the account's name not given to her: " + err.Error())
	}
}
