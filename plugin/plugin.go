// Package plugin is Nina's WhatsApp channel as a WASM module on her contract (nina-live wasmplug/ABI.md): a linked
// device of a WhatsApp number, carrying only WhatsApp's transport. Her side of the channel — the messages she keeps,
// whom she answers, throttling, her answers, chat_read, her screens — is Nina's channel layer (nina-live chat/,
// docs/design/channels.md); the frameworks (the websocket, Noise, the binary codec, protobuf, Signal, keys, the
// store) are Nina's too (wire/). What is WhatsApp's is here, rewritten from whatsmeow (go.mau.fi/whatsmeow, MPL-2.0;
// NOTICE) as a state machine driven by her calls, without goroutines:
//
//   - Tick, every second: connect when due (backoff after a failure), keepalive pings, a QR's next code, requests
//     timed out, the WhatsApp Web version checked;
//   - Recv: its socket's events (the Noise handshake, then nodes) and its HTTP request's end;
//   - UI: her calls (/chat/send, /chat/typing, her settings' /whatsapp/…) and its card's (/ui/…).
//
// Linking (by code or by QR) makes it a new device of the number; an exported store of the old process plugin
// (cmd/nina-whatsapp-export) makes it the same device again, without relinking.
package plugin

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// Channel is its name on Nina's channel layer (plugin.yaml module.channel).
const Channel = "whatsapp"

// Defaults: WhatsApp Web's websocket and origin, its certificates' root key.
const (
	DefaultServer = "wss://web.whatsapp.com/ws/chat"
	Origin        = "https://web.whatsapp.com"
	// whatsmeow's WACertPubKey: the key that signs the intermediate certificate of WhatsApp's Noise server.
	rootKey = "142375574d0a587166aae71ebe516437c4a28b73e3695c6ce1f7f9545da8ee6b"
)

// The connection's states, as its card says them.
const (
	Unlinked   = "unlinked"   // no number: link by code or by QR
	Linking    = "linking"    // a link under way (a code or a QR shown)
	Connecting = "connecting" // linked, connecting
	Connected  = "connected"  // linked and logged in
	Waiting    = "waiting"    // a failure waited out (Why)
	LoggedOut  = "logged_out" // the phone removed it: link again
)

const (
	firstBackoff, maxBackoff = 2 * time.Second, 5 * time.Minute
	keepEvery                = 25 * time.Second // whatsmeow: 20-30 s
	keepDead                 = 3 * time.Minute  // no answer this long: the connection is dead
	iqWait                   = 75 * time.Second
	linkWindow               = 160 * time.Second // WhatsApp closes a login's socket after ~160 s
	wantPrekeys              = 50
	minPrekeys               = 5
	firstPrekeys             = 200
)

// settings are what it keeps (config_set, mode 600 in its data folder): the account it is a device of. Its keys are
// Nina's (her held keys and Signal store), never here.
type settings struct {
	JID      string // its device: number:device@s.whatsapp.net
	LID      string // the same as a LID
	PushName string
	Platform string
	Business string
	Account  []byte   // its ADVSignedDeviceIdentity (the account's signature of this device), sent with a first message
	Server   string   // its websocket ("" WhatsApp's; tests give their own)
	Root     string   // its certificates' root key, hex ("" WhatsApp's; tests give their own)
	Version  string   // WhatsApp Web's version, as last read
	Mapped   bool     // the old plugin's answer mode carried onto her settings
	Migrated bool     // linked by importing the old plugin's store
	Keep     []string // the old plugin's keep setting: kept as read, never a filter (every message is told to her; her channel layer decides what she answers)
	NCT      []byte   // the account's NCT salt (cstoken), when the old store had one
	Owner    string   // the account's first name, as its own messages carry it: her one word in a group (her channel layer's names)
	// OwnerName: the account's whole name, as its own messages carry it: the name her messages carry (her channel
	// layer's account), whoever stands in for her
	OwnerName string
	// OwnerPhone: the person's own number, as they gave it on its card ("Your own number"; never guessed, "" no
	// one): her channel layer's owner, whose own direct words alone are heard as theirs (nina-live chat
	// Settings.Owner; nina-controller on s-d94b4fc0, 2026-12-18)
	OwnerPhone string
}

// Plugin is its state: bounded (caches cleared past their size, buffers made once).
type Plugin struct {
	toldN    int    // messages given to her channel layer (recv.go: its log's line for each)
	word0    string // her word on the last one
	keys0    string // the last message's fields (their names)
	settling bool   // linked, its first login and prekeys still to come: Nina kept running (settled)
	H        Host

	set settings
	me  JID // its device (zero: not linked)
	lid JID // its device as a LID

	state string
	why   string
	check selfCheck // health.go
	lost  time.Time // linked and not connected since (zero: connected, or not linked)

	// the connection
	sock      uint32 // its socket (0 none)
	stage     int    // stageHello, stageOpen
	loggedIn  bool
	due       time.Time // the next connect
	backoff   time.Duration
	lastRecv  time.Time
	nextPing  time.Time
	pingID    string
	expect    bool // a close it caused or awaits (a link's restart, an unlink)
	stopped   bool // replaced by another of its kind: until the person connects it again
	idCount   int
	idPrefix  string
	pending   map[string]*iq
	connectAt time.Time

	link linking

	// what it knows of WhatsApp's people and groups
	groups  map[string]*group
	devices map[string]*devList
	recent  []sent // the last messages, to quote in an answer
	retries map[string]int
	showing []string          // the groups her settings show (names), as she last said
	makings []*making         // groups she is making (group.go), the last 8
	names   map[string]string // a person's id on her channel layer → the name they write under, as their messages tell (memory only)

	// the WhatsApp Web version request
	verReq uint32
	verDue time.Time

	jobs    []*job
	sending bool
	sentLog []outgoing

	cfg  [8 << 10]byte
	buf  [64 << 10]byte // a facility's answer
	buf2 [64 << 10]byte
	word [256]byte
	out  []byte // a node being written (made once, grown)
}

type iq struct {
	deadline time.Time
	done     func(resp *Node, err string)
}

type group struct {
	name       string
	addressing string // "lid" or "pn"
	members    []JID
	at         time.Time
}

type devList struct {
	devs []JID
	at   time.Time
}

type sent struct {
	chat, id, sender, text string
}

func (p *Plugin) log(line string) { p.H.Log(line) }

// Start reads its settings; a linked device connects at its first tick.
func (p *Plugin) Start() error {
	p.pending, p.groups, p.devices, p.retries = map[string]*iq{}, map[string]*group{}, map[string]*devList{}, map[string]int{}
	var r [4]byte
	p.H.Random(r[:])
	p.idPrefix = strconv.Itoa(int(r[0])) + "." + strconv.Itoa(int(r[1])<<8|int(r[2])) + "-"
	if err := p.H.ProtoSchema([]byte(schema)); err != nil {
		return errors.New("its schemas: " + err.Error())
	}
	if err := p.load(); err != nil {
		return err
	}
	if !p.linked() {
		p.importOld()
	}
	p.state = Unlinked
	if p.linked() {
		p.state = Connecting
		p.H.StayRunning(true) // online while linked (released when it is forgotten: forget)
	}
	return nil
}

func (p *Plugin) linked() bool { return p.me.User != "" }

// load reads its settings.
func (p *Plugin) load() error {
	n, err := p.H.ConfigGet(p.cfg[:])
	if err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	c := ParseJSON(p.cfg[:n])
	if c == nil {
		return errors.New("its settings are not JSON")
	}
	s := settings{JID: c.Get("jid").Str(), LID: c.Get("lid").Str(), PushName: c.Get("push_name").Str(),
		Platform: c.Get("platform").Str(), Business: c.Get("business").Str(), Account: c.Get("account").Bytes(),
		Server: c.Get("server").Str(), Root: c.Get("root").Str(), Version: c.Get("version").Str(),
		Mapped: c.Get("mapped").Str() == "true", Migrated: c.Get("migrated").Str() == "true"}
	s.NCT = c.Get("nct").Bytes()
	s.Owner = c.Get("owner").Str()
	s.OwnerName = c.Get("owner_name").Str()
	s.OwnerPhone = c.Get("owner_phone").Str()
	for _, k := range c.Get("keep").Vals {
		s.Keep = append(s.Keep, k.Str())
	}
	p.set = s
	p.me, p.lid = JID{}, JID{}
	if j, ok := ParseJID(s.JID); ok && s.JID != "" && len(s.Account) > 0 {
		p.me = j
		p.lid, _ = ParseJID(s.LID)
	}
	return nil
}

func (p *Plugin) save() {
	s := p.set
	b := append(p.cfg[:0], '{')
	b = jfield(b, "jid", s.JID)
	b = jfield(b, "lid", s.LID)
	b = jfield(b, "push_name", s.PushName)
	b = jfield(b, "platform", s.Platform)
	b = jfield(b, "business", s.Business)
	b = jbytes(b, "account", s.Account)
	if s.Server != "" {
		b = jfield(b, "server", s.Server)
	}
	if s.Root != "" {
		b = jfield(b, "root", s.Root)
	}
	b = jfield(b, "version", s.Version)
	b = jbool(b, "mapped", s.Mapped)
	b = jbool(b, "migrated", s.Migrated)
	if s.Owner != "" {
		b = jfield(b, "owner", s.Owner)
	}
	if s.OwnerName != "" {
		b = jfield(b, "owner_name", s.OwnerName)
	}
	if s.OwnerPhone != "" {
		b = jfield(b, "owner_phone", s.OwnerPhone)
	}
	if len(s.NCT) > 0 {
		b = jbytes(b, "nct", s.NCT)
	}
	if len(s.Keep) > 0 {
		b = append(jkey(b, "keep"), '[')
		for i, k := range s.Keep {
			if i > 0 {
				b = append(b, ',')
			}
			b = jstr(b, k)
		}
		b = append(b, ']')
	}
	b = append(b, '}')
	if err := p.H.ConfigSet(b); err != nil {
		p.log("its settings not kept: " + err.Error())
	}
}

// Tick: connect when due, keep the connection alive, end what timed out.
func (p *Plugin) Tick(now time.Time) {
	p.judge(now)
	for id, w := range p.pending {
		if now.After(w.deadline) {
			delete(p.pending, id)
			w.done(nil, "no answer from WhatsApp")
		}
	}
	p.versionTick(now)
	p.linkTick(now)
	if p.sock == 0 {
		if !p.stopped && (p.linked() || p.link.mode != "") && !now.Before(p.due) {
			p.connect(now)
		}
		return
	}
	if p.stage == stageOpen && p.loggedIn && now.After(p.nextPing) {
		p.ping(now)
	}
	if !p.lastRecv.IsZero() && now.Sub(p.lastRecv) > keepDead {
		p.drop(now, "no word from WhatsApp for "+keepDead.String())
	}
}

// fail is a failure waited out (2 s doubling to 5 minutes), said on its card.
func (p *Plugin) fail(now time.Time, why string) {
	p.backoff = min(max(2*p.backoff, firstBackoff), maxBackoff)
	p.due = now.Add(p.backoff)
	if p.why != why || p.state != Waiting {
		p.log(why + " (again in " + p.backoff.String() + ")")
	}
	if p.linked() {
		p.state, p.why = Waiting, why
	}
	p.event()
}

// say sets its state and tells its card.
func (p *Plugin) say(state, why string) {
	p.state, p.why = state, why
	p.event()
}

// State is what its card shows: never a key, the number masked.
func (p *Plugin) State() []byte {
	b := append([]byte(nil), '{')
	b = jfield(b, "state", p.state)
	b = jbool(b, "linked", p.linked())
	b = jbool(b, "connected", p.loggedIn)
	if p.linked() {
		b = jfield(b, "number", mask(p.me.User))
		b = jfield(b, "name", p.set.PushName)
	}
	if p.set.OwnerPhone != "" {
		b = jfield(b, "owner", mask(p.set.OwnerPhone))
	}
	b = jfield(b, "error", p.why)
	if p.link.mode != "" {
		b = jfield(b, "linking", p.link.mode)
		if p.link.code != "" {
			b = jfield(b, "code", p.link.code)
		}
		if p.link.qr != "" {
			b = jfield(b, "qr", p.link.qr)
		}
		b = jint(b, "left", int64(max(0, p.link.until.Sub(p.H.Now())/time.Second)))
	}
	if p.set.Migrated {
		b = jbool(b, "migrated", true)
	}
	b = jfield(b, "channel", Channel)
	return append(b, '}')
}

// mask: a number with all but its last four digits hidden.
func mask(n string) string {
	if len(n) <= 4 {
		return n
	}
	return strings.Repeat("•", len(n)-4) + n[len(n)-4:]
}

// event tells its card its state (plugin_event whatsapp_state).
func (p *Plugin) event() {
	b := append([]byte(`{"kind":"whatsapp_state","data":`), p.State()...)
	if err := p.H.Tell("plugin_event", append(b, '}')); err != nil {
		p.log("its card not told: " + err.Error())
	}
}

// legacy tells her settings' WhatsApp card (nina-cards.js, wa_status) what the process plugin told it.
func (p *Plugin) legacy(state string, kv ...string) {
	b := append([]byte(`{"kind":"wa_status","data":{`), `"state":`...)
	b = jstr(b, state)
	for i := 0; i+1 < len(kv); i += 2 {
		b = jfield(b, kv[i], kv[i+1])
	}
	p.H.Tell("plugin_event", append(b, '}', '}'))
}

// newID is a request's id.
func (p *Plugin) newID() string {
	p.idCount++
	return p.idPrefix + strconv.Itoa(p.idCount)
}

// msgID is a new message's id, as WhatsApp Web makes them (3EB0 and 18 hex digits).
func (p *Plugin) msgID() string {
	var r [9]byte
	p.H.Random(r[:])
	return "3EB0" + strings.ToUpper(hexOf(r[:]))
}
