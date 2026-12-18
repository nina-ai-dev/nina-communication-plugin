// Portions derived from whatsmeow (go.mau.fi/whatsmeow, Copyright (c) 2021 Tulir Asokan, MPL-2.0; NOTICE):
// handshake.go (the Noise handshake's messages and the server's certificate chain), store/clientpayload.go (the
// login and registration payloads), connectionevents.go, keepalive.go, request.go — as a state machine on Nina's
// socket (wire/sock: its frames, Noise and the binary codec are hers).

package plugin

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

const (
	stageHello = 1 // the Noise handshake: its server's hello awaited
	stageOpen  = 2 // the channel open: nodes both ways
)

// whatsmeow's default WhatsApp Web version, until the current one is read.
const defaultVersion = "2.3000.1054751086"

// proto helpers: a message between its JSON and its wire form, through Nina's transcoder and the module's schemas.

func (p *Plugin) decode(typ string, b []byte) (*J, error) {
	n, err := p.H.ProtoDecode(typ, b, p.buf2[:])
	if err != nil {
		return nil, errors.New(typ + ": " + err.Error())
	}
	j := ParseJSON(p.buf2[:n])
	if j == nil {
		return nil, errors.New(typ + ": not JSON")
	}
	return j, nil
}

const (
	tHandshake = "WAWebProtobufsWa6.HandshakeMessage"
	tPayload   = "WAWebProtobufsWa6.ClientPayload"
	tCert      = "WACert.CertChain"
	tCertInfo  = "WACert.CertChain.NoiseCertificate.Details"
	tProps     = "WACompanionReg.DeviceProps"
	tAdvHMAC   = "WAAdv.ADVSignedDeviceIdentityHMAC"
	tAdvSigned = "WAAdv.ADVSignedDeviceIdentity"
	tAdvDevice = "WAAdv.ADVDeviceIdentity"
	tMessage   = "WAWebProtobufsE2E.Message"
)

func (p *Plugin) pbEncode(typ string, doc []byte) ([]byte, error) {
	n, err := p.H.ProtoEncode(typ, doc, p.buf2[:])
	if err != nil {
		return nil, errors.New(typ + ": " + err.Error())
	}
	return append([]byte(nil), p.buf2[:n]...), nil
}

// connect opens its socket: WhatsApp Web's, Noise with its static key held by Nina ("noise"), the binary codec.
func (p *Plugin) connect(now time.Time) {
	var pub [32]byte
	if p.H.KeyPublic("noise", &pub) != nil {
		if err := p.H.KeyNew("noise", &pub); err != nil {
			p.fail(now, "its Noise key: "+err.Error())
			return
		}
	}
	server := p.set.Server
	if server == "" {
		server = DefaultServer
	}
	spec := server + "\nOrigin: " + Origin + "\n\nFrame: len24\nIntro: 57410603\nNoise: XX_25519_AESGCM_SHA256\n" +
		"Noise-Key: noise\nPrologue: 57410603\nCodec: wa-binary\n"
	id, err := p.H.SockOpen([]byte(spec))
	if err != nil {
		p.fail(now, "not connected: "+err.Error())
		return
	}
	p.sock, p.stage, p.loggedIn, p.lastRecv, p.connectAt, p.expect = id, stageHello, false, now, now, false
	if p.linked() && p.state != Connected {
		p.say(Connecting, p.why)
	}
}

// drop closes its socket after a failure; it connects again after a wait.
func (p *Plugin) drop(now time.Time, why string) {
	if p.sock != 0 {
		p.H.SockClose(p.sock)
	}
	p.closed()
	p.fail(now, why)
}

// closed forgets the connection's state (its socket is gone).
func (p *Plugin) closed() {
	p.sock, p.stage, p.loggedIn, p.lastRecv, p.pingID = 0, 0, false, time.Time{}, ""
	pend := p.pending
	p.pending = map[string]*iq{}
	for _, w := range pend {
		w.done(nil, "the connection closed")
	}
}

// Recv is an event of its socket or of its HTTP request (nina_recv); its answer is sent on the socket at once.
func (p *Plugin) Recv(id uint32, kind int, b []byte) []byte {
	now := p.H.Now()
	if id != 0 && id == p.verReq {
		p.versionAnswer(now, kind, b)
		return nil
	}
	if id == 0 || id != p.sock {
		return nil
	}
	p.lastRecv = now
	switch kind {
	case RecvOpen: // our ephemeral key: the client's hello, at once
		doc := jbytes([]byte(`{"clientHello":{`), "ephemeral", b)
		hello, err := p.pbEncode(tHandshake, append(doc, '}', '}'))
		if err != nil {
			p.drop(now, err.Error())
			return nil
		}
		return hello
	case RecvFrame:
		if p.stage == stageHello {
			if err := p.serverHello(b); err != nil {
				p.drop(now, "WhatsApp's handshake: "+err.Error())
			}
			return nil
		}
		n := ParseNode(b)
		if n == nil {
			p.log("a frame that is not a node: " + strconv.Itoa(len(b)) + " bytes")
			return nil
		}
		p.node(now, n)
	case RecvClosed:
		p.closed()
		if p.expect || p.stopped {
			p.due, p.backoff = now, 0
			p.expect = false
			return nil
		}
		why := string(b)
		if p.link.mode != "" && !p.linked() {
			p.linkEnded("WhatsApp closed the link (" + why + ")")
			return nil
		}
		p.fail(now, "WhatsApp closed the connection: "+why)
	case RecvRefused:
		p.log("a frame larger than its buffer, not read: " + string(b))
	}
	return nil
}

// serverHello: the handshake's second message read, the server's certificate checked, ours sent.
func (p *Plugin) serverHello(b []byte) error {
	hm, err := p.decode(tHandshake, b)
	if err != nil {
		return err
	}
	sh := hm.Get("serverHello")
	eph, st, pl := sh.Get("ephemeral").Bytes(), sh.Get("static").Bytes(), sh.Get("payload").Bytes()
	if len(eph) != 32 || len(st) == 0 || len(pl) == 0 {
		return errors.New("its hello lacks parts")
	}
	hello := append(append(append([]byte(nil), eph...), st...), pl...)
	n, err := p.H.NoiseHello(p.sock, hello, p.buf[:])
	if err != nil {
		return err
	}
	if n < 32 {
		return errors.New("its static key")
	}
	static := append([]byte(nil), p.buf[:32]...)
	if err := p.checkCert(p.buf[32:n], static); err != nil {
		return errors.New("its certificate: " + err.Error())
	}
	payload, err := p.clientPayload()
	if err != nil {
		return err
	}
	n, err = p.H.NoiseFinish(p.sock, payload, p.buf[:])
	if err != nil {
		return err
	}
	doc := jbytes(append([]byte(nil), `{"clientFinish":{`...), "static", p.buf[:48])
	doc = jbytes(doc, "payload", p.buf[48:n])
	fin, err := p.pbEncode(tHandshake, append(doc, '}', '}'))
	if err != nil {
		return err
	}
	if err := p.H.SockSend(p.sock, fin); err != nil {
		return err
	}
	p.stage = stageOpen
	return nil
}

// checkCert: the server's certificate chain, its intermediate signed by WhatsApp's root key, its leaf by the
// intermediate, the leaf's key the server's static key, both valid now (whatsmeow's verifyServerCert).
func (p *Plugin) checkCert(b, static []byte) error {
	chain, err := p.decode(tCert, b)
	if err != nil {
		return err
	}
	root, ok := unhex(rootKey)
	if p.set.Root != "" {
		root, ok = unhex(p.set.Root)
	}
	if !ok || len(root) != 32 {
		return errors.New("its root key")
	}
	inter, leaf := chain.Get("intermediate"), chain.Get("leaf")
	id, is, ld, ls := inter.Get("details").Bytes(), inter.Get("signature").Bytes(), leaf.Get("details").Bytes(), leaf.Get("signature").Bytes()
	if id == nil || len(is) != 64 || ld == nil || len(ls) != 64 {
		return errors.New("parts missing")
	}
	if !p.H.Verify(root, id, is) {
		return errors.New("the intermediate's signature")
	}
	idet, err := p.decode(tCertInfo, id)
	if err != nil {
		return err
	}
	ikey := idet.Get("key").Bytes()
	if idet.Get("issuerSerial").Int() != 0 || len(ikey) != 32 {
		return errors.New("the intermediate's issuer or key")
	}
	if !p.H.Verify(ikey, ld, ls) {
		return errors.New("the leaf's signature")
	}
	ldet, err := p.decode(tCertInfo, ld)
	if err != nil {
		return err
	}
	if ldet.Get("issuerSerial").Int() != idet.Get("serial").Int() {
		return errors.New("the leaf's issuer")
	}
	if string(ldet.Get("key").Bytes()) != string(static) {
		return errors.New("its key is not the server's")
	}
	now := p.H.Now().Unix()
	for _, d := range []*J{idet, ldet} {
		if now < d.Get("notBefore").Int() || now > d.Get("notAfter").Int() {
			return errors.New("not valid now")
		}
	}
	return nil
}

// version is WhatsApp Web's, as its client payload says it.
func (p *Plugin) version() (a, b, c string) {
	v := p.set.Version
	if v == "" {
		v = defaultVersion
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		parts = strings.Split(defaultVersion, ".")
	}
	return parts[0], parts[1], parts[2]
}

// clientPayload: the login of its device, or (not linked) the registration of a new one (whatsmeow's
// store/clientpayload.go; its OS shown on the phone as "Nina", as the process plugin's).
func (p *Plugin) clientPayload() ([]byte, error) {
	va, vb, vc := p.version()
	b := append([]byte(nil), `{"userAgent":{"platform":"WEB","appVersion":{"primary":`...)
	b = append(b, va...)
	b = append(b, `,"secondary":`...)
	b = append(b, vb...)
	b = append(b, `,"tertiary":`...)
	b = append(b, vc...)
	b = append(b, `},"mcc":"000","mnc":"000","osVersion":"0.1","manufacturer":"","device":"Desktop","osBuildNumber":"0.1",`+
		`"releaseChannel":"RELEASE","localeLanguageIso6391":"en","localeCountryIso31661Alpha2":"US"},`+
		`"webInfo":{"webSubPlatform":"WEB_BROWSER"},"connectType":"WIFI_UNKNOWN","connectReason":"USER_ACTIVATED"`...)
	if p.linked() {
		b = jfield(b, "username", p.me.User)
		b = jint(b, "device", int64(p.me.Device))
		b = jbool(b, "passive", true)
		b = jbool(b, "pull", true)
		b = jbool(b, "lidDbMigrated", true)
		b = jint(b, "lc", 1)
		return p.pbEncode(tPayload, append(b, '}'))
	}
	var id [36]byte
	if err := p.H.SignalIdentity(&id); err != nil {
		return nil, err
	}
	n, err := p.H.SignalPrekeys(0, p.buf2[:])
	if err != nil {
		return nil, err
	}
	pk := ParseJSON(p.buf2[:n])
	sg := pk.Get("signed")
	skid := sg.Get("id").Int()
	props, err := p.pbEncode(tProps, []byte(`{"os":"Nina","version":{"primary":1,"secondary":0,"tertiary":0},"platformType":"UNKNOWN","requireFullSync":false}`))
	if err != nil {
		return nil, err
	}
	var hash [16]byte
	p.H.MD5([]byte(va+"."+vb+"."+vc), &hash)
	b = append(jkey(b, "devicePairingData"), '{')
	b = jbytes(b, "eRegid", id[32:36])
	b = jbytes(b, "eKeytype", []byte{5})
	b = jbytes(b, "eIdent", id[:32])
	b = jbytes(b, "eSkeyID", []byte{byte(skid >> 16), byte(skid >> 8), byte(skid)})
	b = jbytes(b, "eSkeyVal", sg.Get("pub").Bytes())
	b = jbytes(b, "eSkeySig", sg.Get("sig").Bytes())
	b = jbytes(b, "buildHash", hash[:])
	b = jbytes(b, "deviceProps", props)
	b = append(b, '}')
	b = jbool(b, "passive", false)
	b = jbool(b, "pull", false)
	return p.pbEncode(tPayload, append(b, '}'))
}

// send writes a node on its socket.
func (p *Plugin) send(n *Node) error {
	if p.sock == 0 || p.stage != stageOpen {
		return errors.New("not connected")
	}
	p.out = n.JSON(p.out[:0])
	if err := p.H.SockSend(p.sock, p.out); err != nil {
		return errors.New("not sent: " + err.Error())
	}
	return nil
}

// query sends an IQ; done gets its answer (or why none came: an error's text, the connection gone, its wait over).
func (p *Plugin) query(xmlns, typ, to string, done func(*Node, string), content ...*Node) string {
	id := p.newID()
	n := N("iq", "id", id, "xmlns", xmlns, "type", typ, "to", to).Add(content...)
	if err := p.send(n); err != nil {
		if done != nil {
			done(nil, err.Error())
		}
		return ""
	}
	if done == nil {
		done = func(*Node, string) {}
	}
	p.pending[id] = &iq{deadline: p.H.Now().Add(iqWait), done: done}
	return id
}

// iqError is an IQ's error answer as text ("" none).
func iqError(n *Node) string {
	if n.Attr("type") != "error" {
		return ""
	}
	e := n.Child("error")
	return "error " + e.Attr("code") + " " + e.Attr("text")
}

// ack acknowledges a node, as whatsmeow's sendAck.
func (p *Plugin) ack(n *Node) {
	a := N("ack", "class", n.Tag, "id", n.Attr("id"), "to", n.Attr("from"), "participant", n.Attr("participant"),
		"recipient", n.Attr("recipient"))
	if t := n.Attr("type"); n.Tag != "message" && t != "" {
		a.Set("type", t)
	}
	p.send(a)
}

// node dispatches what the server sent.
func (p *Plugin) node(now time.Time, n *Node) {
	if p.link.mode != "" && !p.linked() { // a link's steps, told (tags only: no number, no key)
		k := ""
		if len(n.Kids) > 0 {
			k = " " + n.Kids[0].Tag
		}
		p.log("link by " + p.link.mode + ": WhatsApp sent " + n.Tag + "(" + n.Attr("type") + ")" + k)
	}
	switch n.Tag {
	case "iq":
		p.onIQ(now, n)
	case "success":
		p.onSuccess(now, n)
	case "failure":
		p.onFailure(now, n)
	case "stream:error":
		p.onStreamError(now, n)
	case "message":
		p.onMessage(now, n)
	case "receipt":
		p.onReceipt(n)
	case "notification":
		p.onNotification(now, n)
	case "call":
		p.ack(n)
	case "ack":
		if w := p.pending[n.Attr("id")]; w != nil {
			delete(p.pending, n.Attr("id"))
			w.done(n, n.Attr("error"))
		}
	case "xmlstreamend":
		p.drop(now, "WhatsApp ended the stream")
	}
}

func (p *Plugin) onIQ(now time.Time, n *Node) {
	id := n.Attr("id")
	if t := n.Attr("type"); t == "result" || t == "error" {
		if w := p.pending[id]; w != nil {
			delete(p.pending, id)
			if id == p.pingID {
				p.pingID = ""
			}
			w.done(n, iqError(n))
			return
		}
	}
	if n.Attr("from") != ServerJID {
		return
	}
	if n.Attr("xmlns") == "urn:xmpp:ping" {
		p.send(N("iq", "to", ServerJID, "id", id, "type", "result"))
		return
	}
	if len(n.Kids) != 1 {
		return
	}
	switch n.Kids[0].Tag {
	case "pair-device":
		p.onPairDevice(now, n)
	case "pair-success":
		p.onPairSuccess(now, n)
	}
}

// onSuccess: logged in. Its LID kept, its prekeys topped up, made active, present, its groups read.
func (p *Plugin) onSuccess(now time.Time, n *Node) {
	if !p.linked() {
		return
	}
	p.loggedIn, p.backoff, p.nextPing = true, 0, now.Add(keepEvery)
	if l, ok := ParseJID(n.Attr("lid")); ok && n.Attr("lid") != "" && l.String() != p.set.LID {
		p.set.LID, p.lid = l.String(), l
		p.save()
	}
	p.remember(p.me.NonAD(), p.lid.NonAD())
	p.query("encrypt", "get", ServerJID, func(r *Node, err string) {
		if err != "" || r == nil {
			p.log("its prekeys' count: " + err)
			return
		}
		c, _ := strconv.Atoi(r.Child("count").Attr("value"))
		if c < minPrekeys {
			p.uploadPrekeys(c == 0)
			return
		}
		p.settled()
	}, N("count"))
	p.query("passive", "set", ServerJID, nil, N("active"))
	if name := p.set.PushName; name != "" { // a presence names the account: never a name it was not given (as
		p.send(N("presence", "type", "available", "name", name)) // whatsmeow's ErrNoPushName). "Nina" renamed the person's
	} // own number on the maintainer's Pixel, 2026-12-09: their messages were shown as Nina's
	p.loadGroups()
	p.mapModes()
	p.tellNames()
	if p.set.OwnerPhone != "" { // the card's own number, given again (her settings may have lost it); none: hers stay
		p.tellOwner()
	}
	p.say(Connected, "")
	p.legacy("connected")
	p.log("connected as a linked device of the number ending " + last4(p.me.User))
	p.runJobs()
}

func last4(s string) string {
	if len(s) > 4 {
		return s[len(s)-4:]
	}
	return s
}

// onFailure: the server refused the login. 401 and its kin: the phone removed this device.
func (p *Plugin) onFailure(now time.Time, n *Node) {
	reason := n.Attr("reason")
	switch reason {
	case "401", "403", "406":
		p.loggedOut(now, "WhatsApp logged it out ("+reason+"): link it again")
	case "405":
		p.stopped = true
		p.H.SockClose(p.sock)
		p.closed()
		p.say(Waiting, "WhatsApp says this client is outdated (405)")
	default:
		p.drop(now, "WhatsApp refused the login ("+reason+")")
	}
}

func (p *Plugin) onStreamError(now time.Time, n *Node) {
	code := n.Attr("code")
	conflict := n.Child("conflict").Attr("type")
	switch {
	case code == "515": // restart: after a link, log in as the new device
		p.expect = true
		p.H.SockClose(p.sock)
		p.closed()
		p.expect = false
		p.due, p.backoff = now, 0
	case code == "401" && conflict == "device_removed":
		p.loggedOut(now, "the phone removed this linked device: link it again")
	case conflict == "replaced":
		p.stopped = true
		p.H.SockClose(p.sock)
		p.closed()
		p.say(Waiting, "another program logged in as this device (the old plugin still running?): stopped until Connect")
		p.log(p.why)
	default:
		p.drop(now, "WhatsApp's stream error "+code)
	}
}

// loggedOut: the device is gone from the number; everything of it forgotten.
func (p *Plugin) loggedOut(now time.Time, why string) {
	if p.sock != 0 {
		p.H.SockClose(p.sock)
	}
	p.closed()
	p.forget()
	p.say(LoggedOut, why)
	p.legacy("logged_out", "reason", why)
	p.log(why)
}

// ping is a keepalive (iq w:p); unanswered for keepDead, the connection is dropped (Tick).
func (p *Plugin) ping(now time.Time) {
	p.nextPing = now.Add(keepEvery)
	if p.pingID != "" {
		return
	}
	p.pingID = p.query("w:p", "get", ServerJID, func(r *Node, err string) { p.pingID = "" })
}

// The WhatsApp Web version its payload says: read from web.whatsapp.com's page once a day (whatsmeow's
// GetLatestVersion), through http_start so that it never holds the module.

func (p *Plugin) versionTick(now time.Time) {
	if p.verReq != 0 || now.Before(p.verDue) || p.set.Server != "" {
		return
	}
	id, err := p.H.HTTPStart([]byte("GET " + Origin + "\nUser-Agent: Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/148.0.0.0 Safari/537.36\nSec-Fetch-Dest: document\nSec-Fetch-Mode: navigate\n" +
		"Sec-Fetch-Site: none\nAccept: text/html\nAccept-Language: en-US,en;q=0.9\nNina-Timeout: 30\n\n"))
	if err != nil {
		p.verDue = now.Add(time.Hour)
		return
	}
	p.verReq, p.verDue = id, now.Add(24*time.Hour)
}

func (p *Plugin) versionAnswer(now time.Time, kind int, b []byte) {
	p.verReq = 0
	if kind != RecvAnswer {
		p.verDue = now.Add(time.Hour)
		return
	}
	const key = `"client_revision":`
	s := strings.ReplaceAll(string(b), `\"`, `"`)
	i := strings.Index(s, key)
	if !strings.HasPrefix(s, "200\n") || i < 0 {
		p.verDue = now.Add(time.Hour)
		return
	}
	j := i + len(key)
	k := j
	for k < len(s) && s[k] >= '0' && s[k] <= '9' {
		k++
	}
	if k == j {
		return
	}
	if v := "2.3000." + s[j:k]; v != p.set.Version {
		p.set.Version = v
		p.save()
		p.log("WhatsApp Web " + v)
	}
}
