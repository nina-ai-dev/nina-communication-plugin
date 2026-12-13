package plugin

import (
	"errors"
	"strconv"
	"strings"
)

// A group she makes (the user and nina-controller, 2026-12-13): one deed, narrow. Her channel layer (nina-live
// chat/) asks only after her rules and the person's yes, and names only people of her book (members of her groups);
// this makes the group with them and, for those WhatsApp would not add (their privacy settings), gets its invite link.
// Nothing else: no member is added or removed later.
//
// A route answers at once, and the server later: /chat/group-create starts it and gives a key; /chat/group with that
// key gives its state (pending, made, failed), as whatsmeow's CreateGroup and GetGroupInviteLink read the answers.

// MaxGroupMembers: the most people one group of hers is made with.
const MaxGroupMembers = 20

type making struct {
	key, subject, err string
	done              bool
	group             string   // the new group's id
	added, refused    []string // members by their id on her channel layer
	link              string   // its invite link, when some were refused
}

// groupCreate starts making a group: subject, and the members' ids (numbers or LIDs) on her channel layer.
func (p *Plugin) groupCreate(subject string, members []string) (int, []byte) {
	subject = strings.TrimSpace(subject)
	switch {
	case !p.loggedIn:
		return failed(errors.New("not connected"))
	case subject == "" || len(subject) > 100:
		return failed(errors.New("subject: 1 to 100 characters"))
	case len(members) == 0 || len(members) > MaxGroupMembers:
		return failed(errors.New("members: 1 to 20"))
	}
	var ps []*Node
	seen := map[string]bool{}
	for _, m := range members {
		j, ok := ParseJID(strings.TrimSpace(m))
		if !ok || (j.Server != SrvUser && j.Server != SrvLID) {
			return failed(errors.New("not a person's id: " + m))
		}
		j = j.NonAD()
		if p.mine(j) || seen[j.String()] {
			continue
		}
		seen[j.String()] = true
		ps = append(ps, N("participant", "jid", j.String()))
	}
	if len(ps) == 0 {
		return failed(errors.New("members: nobody but itself"))
	}
	mk := &making{key: p.msgID(), subject: subject}
	if len(p.makings) >= 8 {
		p.makings = p.makings[1:]
	}
	p.makings = append(p.makings, mk)
	p.query("w:g2", "set", "@"+SrvGroup, func(r *Node, err string) {
		if err == "" && r != nil {
			err = iqError(r)
		}
		g := (*Node)(nil)
		if r != nil {
			g = r.Child("group")
		}
		if err != "" || g == nil || g.Attr("id") == "" {
			mk.done, mk.err = true, "not made: "+firstNonEmpty(err, "no group in the answer")
			p.log("a group not made: " + mk.err)
			return
		}
		jid := JID{User: g.Attr("id"), Server: SrvGroup}
		if j, ok := ParseJID(g.Attr("id")); ok && j.Server == SrvGroup {
			jid = j
		}
		mk.group = jid.String()
		for _, m := range g.Children("participant") {
			j, ok := ParseJID(m.Attr("jid"))
			if !ok || p.mine(j) {
				continue
			}
			if e := m.Attr("error"); e != "" && e != "200" {
				mk.refused = append(mk.refused, p.chatID(j))
				continue
			}
			mk.added = append(mk.added, p.chatID(j))
		}
		if c := p.groupOf(g); c != nil { // its members and name known at once, as a group read: those added only
			kept := c.members[:0]
			for _, m := range c.members {
				if !has(mk.refused, p.chatID(m)) {
					kept = append(kept, m)
				}
			}
			c.members = kept
		}
		p.log("a group made: " + strconv.Itoa(len(mk.added)) + " added, " + strconv.Itoa(len(mk.refused)) + " not")
		if len(mk.refused) == 0 {
			mk.done = true
			return
		}
		p.query("w:g2", "get", mk.group, func(r *Node, err string) { // its invite link, for those not added
			if err == "" && r != nil {
				err = iqError(r)
			}
			if err == "" && r != nil {
				if inv := r.Child("invite"); inv != nil && inv.Attr("code") != "" {
					mk.link = "https://chat.whatsapp.com/" + inv.Attr("code")
				}
			}
			if mk.link == "" {
				p.log("its invite link not read: " + err)
			}
			mk.done = true
		}, N("invite"))
	}, N("create", "subject", subject, "key", mk.key).Add(ps...))
	return 200, append(jfield([]byte{'{'}, "key", mk.key), '}')
}

// groupState: a group being made, by its key.
func (p *Plugin) groupState(key string) (int, []byte) {
	for _, mk := range p.makings {
		if mk.key != key || key == "" {
			continue
		}
		b := []byte{'{'}
		switch {
		case !mk.done:
			return 200, append(jfield(b, "state", "pending"), '}')
		case mk.err != "":
			return 200, append(jfield(jfield(b, "state", "failed"), "error", mk.err), '}')
		}
		b = jfield(jfield(jfield(b, "state", "made"), "group", mk.group), "subject", mk.subject)
		b = jlist(jkey(b, "added"), mk.added)
		b = jlist(jkey(b, "refused"), mk.refused)
		if mk.link != "" {
			b = jfield(b, "link", mk.link)
		}
		return 200, append(b, '}')
	}
	return failed(errors.New("no group being made by that key"))
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func has(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
