// Portions derived from whatsmeow's types/jid.go (go.mau.fi/whatsmeow, Copyright (c) 2021 Tulir Asokan, MPL-2.0;
// NOTICE): a JID's text form and its Signal address.

package plugin

import "strconv"

// WhatsApp's servers the module meets.
const (
	SrvUser   = "s.whatsapp.net"
	SrvLID    = "lid"
	SrvGroup  = "g.us"
	SrvBcast  = "broadcast"
	SrvNews   = "newsletter"
	SrvHosted = "hosted"
	SrvHLID   = "hosted.lid"
	SrvBot    = "bot"
	ServerJID = "@s.whatsapp.net"
)

// JID is an address: user[.agent][:device]@server.
type JID struct {
	User   string
	Agent  uint8
	Device uint16
	Server string
}

// ParseJID reads a JID's text (Nina's form: "@server" when it has no user).
func ParseJID(s string) (JID, bool) {
	var j JID
	at := -1
	for i := 0; i < len(s); i++ {
		if s[i] == '@' {
			at = i
		}
	}
	if at < 0 {
		if s == "" {
			return j, false
		}
		j.Server = s
		return j, true
	}
	j.Server = s[at+1:]
	u := s[:at]
	if c := indexOf(u, ':'); c >= 0 {
		d, err := strconv.Atoi(u[c+1:])
		if err != nil || d < 0 || d > 65535 {
			return j, false
		}
		j.Device, u = uint16(d), u[:c]
	}
	if d := indexOf(u, '.'); d >= 0 {
		a, err := strconv.Atoi(u[d+1:])
		if err != nil || a < 0 || a > 255 {
			return j, false
		}
		j.Agent, u = uint8(a), u[:d]
	}
	j.User = u
	return j, j.Server != ""
}

func indexOf(s string, c byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}

func (j JID) String() string {
	if j.User == "" {
		return "@" + j.Server
	}
	s := j.User
	if j.Agent != 0 {
		s += "." + strconv.Itoa(int(j.Agent))
	}
	if j.Device != 0 {
		s += ":" + strconv.Itoa(int(j.Device))
	}
	return s + "@" + j.Server
}

// NonAD is the user's JID without agent and device.
func (j JID) NonAD() JID { return JID{User: j.User, Server: j.Server} }

// IsGroup: a group's.
func (j JID) IsGroup() bool { return j.Server == SrvGroup }

// IsUser: a person's (by number or by LID).
func (j JID) IsUser() bool { return j.Server == SrvUser || j.Server == SrvLID }

// agent is the domain the server stands for (whatsmeow's ActualAgent).
func (j JID) agent() uint8 {
	switch j.Server {
	case SrvUser:
		return 0
	case SrvLID:
		return 1
	case SrvHosted:
		return 128
	case SrvHLID:
		return 129
	}
	return j.Agent
}

// Signal is its device's Signal address, "user[_agent]:device", as whatsmeow names its sessions.
func (j JID) Signal() string {
	u := j.User
	if a := j.agent(); a != 0 {
		u += "_" + strconv.Itoa(int(a))
	}
	return u + ":" + strconv.Itoa(int(j.Device))
}
