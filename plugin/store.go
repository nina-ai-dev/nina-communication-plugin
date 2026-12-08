package plugin

// What it keeps of WhatsApp's people in its own store (kv: Nina's, under its data folder): each number's LID and
// back, as messages, groups and the server tell them (whatsmeow's whatsmeow_lid_map). Bounded by her store's limits.

// remember keeps a number's LID (both non-AD; either empty: nothing).
func (p *Plugin) remember(pn, lid JID) {
	if pn.User == "" || lid.User == "" || pn.Server != SrvUser || lid.Server != SrvLID {
		return
	}
	if p.lidOf(pn.User) == lid.User {
		return
	}
	p.H.KVSet("pn/"+pn.User, []byte(lid.User))
	p.H.KVSet("lid/"+lid.User, []byte(pn.User))
}

// lidOf is a number's LID user ("" unknown).
func (p *Plugin) lidOf(user string) string {
	n, err := p.H.KVGet("pn/"+user, p.word[:])
	if err != nil {
		return ""
	}
	return string(p.word[:n])
}

// pnOf is a LID's number ("" unknown).
func (p *Plugin) pnOf(user string) string {
	n, err := p.H.KVGet("lid/"+user, p.word[:])
	if err != nil {
		return ""
	}
	return string(p.word[:n])
}

// asLID is a JID with its number's LID, device kept (unchanged when not a number or not known).
func (p *Plugin) asLID(j JID) JID {
	if j.Server != SrvUser {
		return j
	}
	if l := p.lidOf(j.User); l != "" {
		return JID{User: l, Device: j.Device, Server: SrvLID}
	}
	return j
}

// asPN is a JID with its LID's number, device kept (unchanged when not a LID or not known).
func (p *Plugin) asPN(j JID) JID {
	if j.Server != SrvLID {
		return j
	}
	if n := p.pnOf(j.User); n != "" {
		return JID{User: n, Device: j.Device, Server: SrvUser}
	}
	return j
}

// mine: the JID is its own account's (by number or LID).
func (p *Plugin) mine(j JID) bool {
	return j.User != "" && (j.User == p.me.User && (j.Server == SrvUser || j.Server == SrvHosted) ||
		j.User == p.lid.User && (j.Server == SrvLID || j.Server == SrvHLID))
}
