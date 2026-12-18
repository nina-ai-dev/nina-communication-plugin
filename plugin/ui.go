package plugin

import (
	"errors"
	"strconv"
	"strings"
)

// UI answers Nina's calls: her channel layer's (/chat/send, /chat/typing), her settings' (/whatsapp/…, as the process
// plugin answered them) and its card's (/ui/…). Answers are JSON. A card's call (her plugin_call) gets only whether it
// failed back, not the answer (nina-live app/processes.go): what its card shows it hears as events — whatsapp_state
// (its state), whatsapp_groups (its groups and those her settings show).
func (p *Plugin) UI(method, path string, body []byte) (int, []byte) {
	a := ParseJSON(body)
	if a == nil {
		a = &J{Kind: 'o'}
	}
	ok := func() (int, []byte) { return 200, p.State() }
	switch path {
	case "/chat/send":
		id, err := p.Send(a.Get("chat").Str(), a.Get("text").Str(), a.Get("reply_to").Str())
		if err != nil {
			return failed(err)
		}
		return 200, append(jfield([]byte{'{'}, "id", id), '}')
	case "/chat/members": // her book (nina-live chat/book.go): a group's members, the names they write under
		return p.members(a.Get("group").Str())
	case "/chat/group-create": // a group she makes (group.go): after her rules and the person's yes, people of her book
		var ms []string
		for _, v := range a.Get("members").Vals {
			ms = append(ms, v.Str())
		}
		return p.groupCreate(a.Get("subject").Str(), ms)
	case "/chat/group": // the group being made, by its key: pending, made, failed
		return p.groupState(a.Get("key").Str())
	case "/chat/typing":
		p.Typing(a.Get("chat").Str()) // a typing sign is never worth a failure
		return 200, []byte("{}")
	case "/ui/state", "/ui/":
		// its card's first state, as every later one: an event (her panel's plugin_call answers the card with her
		// own state, not the module's: the maintainer's Pixel, 2026-12-09, a card opened after the link said "not
		// linked" while connected, until the next change)
		p.event()
		return ok()
	case "/ui/groups": // its card: the groups it is in, those on her screen
		return 200, p.groupsEvent("")
	case "/ui/groups-refresh": // its card's "Read her groups again"
		if !p.loggedIn {
			return failed(errors.New("not connected: its groups are read once it is"))
		}
		p.loadGroups()
		return 200, []byte("{}")
	case "/ui/link-code":
		if err := p.Link("code", a.Get("phone").Str()); err != nil {
			return failed(err)
		}
		return ok()
	case "/ui/link-qr", "/whatsapp/link":
		if err := p.Link("qr", ""); err != nil {
			return failed(err)
		}
		return ok()
	case "/ui/cancel":
		p.CancelLink()
		return ok()
	case "/ui/unlink", "/whatsapp/unlink":
		if err := p.Unlink(); err != nil {
			return failed(err)
		}
		return ok()
	case "/ui/owner": // its card's "Your own number": the person's own, as they type it ("" no one)
		if err := p.setOwner(a.Get("phone").Str()); err != nil {
			return failed(err)
		}
		return ok()
	case "/ui/connect":
		p.stopped, p.backoff, p.due = false, 0, p.H.Now()
		return ok()
	case "/whatsapp/info":
		return 200, p.info()
	case "/whatsapp/refresh":
		if p.loggedIn {
			p.loadGroups()
		}
		return 200, []byte("{}")
	case "/whatsapp/show": // her settings' groups on her screen (whatsapp_show), by name; [] none
		names := []string{}
		for _, v := range a.Get("show").Vals {
			names = append(names, v.Str())
		}
		p.setShow(names)
		p.groupsEvent("")
		return 200, []byte("{}")
	case "/whatsapp/shown":
		b := append(jkey([]byte{'{'}, "show"), '[')
		for i, s := range p.showing {
			if i > 0 {
				b = append(b, ',')
			}
			b = jstr(b, s)
		}
		return 200, append(b, ']', '}')
	case "/nina/answer":
		return 200, []byte("{}")
	}
	return 404, append(jfield([]byte{'{'}, "error", "no such route: "+method+" "+path), '}')
}

// members: a group's members as its last read gave them (its groups are read at login and on "Read her groups
// again"), each by their id on her channel layer (their number, else their LID) and the name they write under, as
// their messages told it ("" none yet); never its own account. Not read yet: an error (her book then takes who wrote).
func (p *Plugin) members(id string) (int, []byte) {
	g := p.groups[id]
	if g == nil {
		return failed(errors.New("its members are not read: not one of its groups, or its groups not read yet"))
	}
	b := append(jkey([]byte{'{'}, "members"), '[')
	for _, m := range g.members {
		if p.mine(m) {
			continue
		}
		if b[len(b)-1] == '}' {
			b = append(b, ',')
		}
		who := p.chatID(m)
		b = append(jfield(jfield(append(b, '{'), "id", who), "name", p.names[who]), '}')
	}
	return 200, append(b, ']', '}')
}

func failed(err error) (int, []byte) {
	b := jfield([]byte{'{'}, "error", err.Error())
	return 400, append(b, '}')
}

// info is her settings' WhatsApp card's state (the process plugin's Info: linked, connected, number, its groups).
func (p *Plugin) info() []byte {
	b := append([]byte(nil), '{')
	b = jbool(b, "linked", p.linked())
	b = jbool(b, "connected", p.loggedIn)
	b = jbool(b, "linking", p.link.mode != "")
	if p.linked() {
		b = jfield(b, "number", mask(p.me.User))
		b = jfield(b, "name", p.set.PushName)
	}
	b = jlist(jkey(b, "groups"), p.groupNames())
	b = append(jkey(b, "keep"), '[')
	for i, k := range p.set.Keep {
		if i > 0 {
			b = append(b, ',')
		}
		b = jstr(b, k)
	}
	b = append(b, ']')
	return append(b, '}')
}

// groupNames: the names of the groups it is in, sorted (a group without a name left out).
func (p *Plugin) groupNames() []string {
	var names []string
	for _, g := range p.groups {
		if g.name != "" {
			names = append(names, g.name)
		}
	}
	sortStrings(names)
	return names
}

// jlist appends a list of strings.
func jlist(b []byte, s []string) []byte {
	b = append(b, '[')
	for i, x := range s {
		if i > 0 {
			b = append(b, ',')
		}
		b = jstr(b, x)
	}
	return append(b, ']')
}

// groupsEvent tells its card its groups (plugin_event whatsapp_groups) and gives them: their names, those her settings
// show (null: none said yet), whether it is connected (its groups are read only then), why they were not read.
func (p *Plugin) groupsEvent(why string) []byte {
	b := append([]byte(nil), '{')
	b = jlist(jkey(b, "groups"), p.groupNames())
	b = jkey(b, "show")
	if p.showing == nil {
		b = append(b, "null"...)
	} else {
		b = jlist(b, p.showing)
	}
	b = jbool(b, "connected", p.loggedIn)
	if why != "" {
		b = jfield(b, "error", why)
	}
	b = append(b, '}')
	ev := append(append([]byte(`{"kind":"whatsapp_groups","data":`), b...), '}')
	if err := p.H.Tell("plugin_event", ev); err != nil {
		p.log("its card not told its groups: " + err.Error())
	}
	return b
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && strings.ToLower(s[j]) < strings.ToLower(s[j-1]); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// setShow: the groups her screen shows, by name, onto her channel layer's settings (chat_set show).
func (p *Plugin) setShow(names []string) {
	p.showing = names
	if len(p.groups) == 0 {
		return // told when its groups are read
	}
	b := append([]byte(nil), `{"channel":"whatsapp","show":{`...)
	first := true
	for id, g := range p.groups {
		on := false
		for _, n := range names {
			if strings.EqualFold(strings.TrimSpace(n), g.name) {
				on = true
			}
		}
		if !first {
			b = append(b, ',')
		}
		first = false
		b = strconv.AppendBool(append(jstr(b, id), ':'), on)
	}
	b = append(b, '}', '}')
	if err := p.H.Tell("chat_set", b); err != nil {
		p.log("its groups shown not set: " + err.Error())
	}
}

// groupsRead: its groups known — the groups to show told, the old settings carried over once, its card told (and her
// settings redrawn: its state's event, which carries their groups to her screens).
func (p *Plugin) groupsRead() {
	if p.showing != nil {
		p.setShow(p.showing)
	}
	p.mapModes()
	p.groupsEvent("")
	p.event()
}

// mapModes carries the process plugin's settings (its config: answer, keep, names, show, min_gap, per_hour) onto
// her channel layer's, once, when it first connects: "self" and "none" are her answering switch off, "named" on.
func (p *Plugin) mapModes() {
	if p.set.Mapped || !p.loggedIn {
		return
	}
	cfg := ParseJSON([]byte(p.H.Env("NINA_PLUGIN_CONFIG")))
	if cfg == nil {
		cfg = &J{Kind: 'o'}
	}
	mode := cfg.Get("answer").Str()
	if mode == "" {
		mode = "self"
	}
	var keep []string
	for _, k := range cfg.Get("keep").Vals {
		keep = append(keep, k.Str())
	}
	p.set.Keep, p.set.Mapped = keep, true
	p.save()
	b := append([]byte(nil), `{"channel":"whatsapp"`...)
	b = jbool(b, "answering", mode == "named") // self (the person's own number) and none: her switch off
	var names []string
	for _, n := range cfg.Get("names").Vals {
		names = append(names, n.Str())
	}
	if len(names) > 0 {
		b = jfield(b, "names", strings.Join(names, ","))
	}
	if g := seconds(cfg.Get("min_gap")); g > 0 {
		b = jint(b, "min_gap", g)
	}
	if n := cfg.Get("per_hour").Int(); n > 0 {
		b = jint(b, "per_hour", n)
	}
	b = append(b, '}')
	if err := p.H.Tell("chat_set", b); err != nil {
		p.log("its old settings not carried over: " + err.Error())
	}
	if show := cfg.Get("show"); show.Len() > 0 && p.showing == nil {
		var names []string
		for _, v := range show.Vals {
			names = append(names, v.Str())
		}
		p.setShow(names)
	}
	p.log("the old plugin's settings carried over (answer " + mode + ")")
}

// seconds reads a duration as the process plugin's config gave it: a number of seconds, or "30s", "2m", "1h".
func seconds(j *J) int64 {
	s := j.Str()
	if s == "" {
		return 0
	}
	unit := int64(1)
	switch s[len(s)-1] {
	case 's':
		s = s[:len(s)-1]
	case 'm':
		s, unit = s[:len(s)-1], 60
	case 'h':
		s, unit = s[:len(s)-1], 3600
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int64(f * float64(unit))
}

// uploadPrekeys gives the server one-time prekeys (whatsmeow's uploadPreKeys): 200 at first, then 50.
func (p *Plugin) uploadPrekeys(initial bool) {
	count := wantPrekeys
	if initial {
		count = firstPrekeys
	}
	var id [36]byte
	if err := p.H.SignalIdentity(&id); err != nil {
		p.log("prekeys: " + err.Error())
		return
	}
	k, err := p.H.SignalPrekeys(count, p.buf2[:])
	if err != nil {
		p.log("prekeys: " + err.Error())
		return
	}
	pk := ParseJSON(p.buf2[:k])
	list := N("list")
	for _, one := range pk.Get("prekeys").Vals {
		list.Add(keyNode("key", one.Get("id").Int(), one.Get("pub").Bytes(), nil))
	}
	sg := pk.Get("signed")
	p.query("encrypt", "set", ServerJID, func(r *Node, err string) {
		if err != "" {
			p.log("prekeys not uploaded: " + err)
			return
		}
		p.log("prekeys uploaded: " + strconv.Itoa(count))
		p.settled()
	}, N("registration").Raw(id[32:36]), N("type").Raw([]byte{5}), N("identity").Raw(id[:32]), list,
		keyNode("skey", sg.Get("id").Int(), sg.Get("pub").Bytes(), sg.Get("sig").Bytes()))
}

// ImportFile is what cmd/nina-whatsapp-export writes beside wire-import.jsonl: the old device's account (no key).
const ImportFile = "whatsapp-import.json"

// importOld makes it the old process plugin's device, from its exported store: its Signal records and Noise key
// into Nina's store (signal_import: they never pass through the module), its account into its settings.
func (p *Plugin) importOld() {
	n, err := p.H.DataGet(ImportFile, p.buf[:])
	if err != nil || n == 0 {
		return
	}
	acc := ParseJSON(p.buf[:n])
	if acc == nil {
		p.log("the old store's export is not JSON: not taken")
		return
	}
	got, err := p.H.SignalImport()
	if err != nil {
		p.log("the old store not taken: " + err.Error())
		return
	}
	var id [36]byte
	if err := p.H.SignalIdentity(&id); err != nil || b64(id[:32]) != b64(acc.Get("identity_pub").Bytes()) {
		p.log("the old store's identity is not Nina's: not taken (link it again)")
		return
	}
	jid, ok := ParseJID(acc.Get("jid").Str())
	account := acc.Get("account").Bytes()
	if !ok || jid.User == "" || len(account) == 0 {
		p.log("the old store's export has no device: not taken")
		return
	}
	lid, _ := ParseJID(acc.Get("lid").Str())
	p.set.JID, p.set.LID, p.set.Account = jid.String(), "", account
	if lid.User != "" {
		p.set.LID = lid.String()
	}
	p.set.PushName, p.set.Platform, p.set.Business = acc.Get("push_name").Str(), acc.Get("platform").Str(), acc.Get("business").Str()
	p.set.NCT, p.set.Migrated = acc.Get("nct").Bytes(), true
	p.me, p.lid = jid, lid
	p.save()
	for _, m := range acc.Get("lid_map").Vals {
		pn, _ := ParseJID(m.Get("pn").Str())
		l, _ := ParseJID(m.Get("lid").Str())
		p.remember(pn.NonAD(), l.NonAD())
	}
	if err := p.H.DataSet(ImportFile, nil); err != nil {
		p.log("the old store's export not removed: " + err.Error())
	}
	p.log("the old plugin's device taken over (" + strconv.Itoa(got) + " records): the number ending " + last4(jid.User))
}
