// Portions derived from whatsmeow (go.mau.fi/whatsmeow, Copyright (c) 2021 Tulir Asokan, MPL-2.0; NOTICE): pair.go
// (pair-device, pair-success: the ADV identity checked and signed), pair-code.go (linking by the phone number's
// code), qrchan.go (a QR's codes in turn), client.go's Logout — on Nina's held keys and primitives: no private key
// enters the module (the code's two DH outputs do: that exchange's own secrets).

package plugin

import (
	"errors"
	"time"
)

// linking is a link under way.
type linking struct {
	mode    string // "code" or "qr"
	phone   string // the number being linked (code)
	raw     string // the code's 8 characters
	code    string // shown: XXXX-XXXX, once WhatsApp took it
	ref     []byte // its pairing reference
	asked   bool   // the code asked for (after the login's first event: the maintainer's lesson)
	refs    []string
	qr      string // the QR shown (a PNG data URL)
	qrNext  time.Time
	adv     []byte // the ADV secret: random for a QR, derived for a code
	until   time.Time
	started time.Time
}

// linkingAlphabet is WhatsApp's base32 for codes (whatsmeow's linkingBase32).
const linkingAlphabet = "123456789ABCDEFGHJKLMNPQRSTVWXYZ"

// Link starts linking it as a new device of a number: by code (the number given; its 8 characters shown, to type on
// the phone under Linked devices → Link a device → Link with phone number instead) or by QR (scanned on the phone).
// The login's socket lasts ~160 s.
func (p *Plugin) Link(mode, phone string) error {
	if p.linked() {
		return errors.New("already linked to a number: unlink it first")
	}
	now := p.H.Now()
	switch mode {
	case "code":
		phone = digits(phone)
		if len(phone) <= 6 {
			return errors.New("the phone number with its country code, e.g. +49 151 …")
		}
		if phone[0] == '0' {
			return errors.New("the number in its international form: its country code first, not 0")
		}
	case "qr":
		phone = ""
	default:
		return errors.New("link by code or by qr")
	}
	if p.sock != 0 {
		p.H.SockClose(p.sock)
		p.closed()
	}
	p.H.KeyDel("pair")
	p.link = linking{mode: mode, phone: phone, until: now.Add(linkWindow), started: now}
	if mode == "qr" {
		p.link.adv = make([]byte, 32)
		p.H.Random(p.link.adv)
	}
	p.stopped, p.backoff, p.due = false, 0, now
	p.state, p.why = Linking, ""
	p.H.KeepRunning("linking WhatsApp")
	p.H.StayRunning(true) // asked while her screen is in front (Android starts no foreground service from behind) // the person types the code, or scans, in WhatsApp: on the same phone, Nina out of sight
	p.connect(now)
	p.event()
	return nil
}

func digits(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b = append(b, s[i])
		}
	}
	return string(b)
}

// CancelLink ends a link under way.
func (p *Plugin) CancelLink() {
	if p.link.mode == "" {
		return
	}
	p.linkEnded("cancelled")
}

// linkEnded: the link is over without a device (why: timeout, cancelled, an error).
func (p *Plugin) linkEnded(why string) {
	mode := p.link.mode
	p.link = linking{}
	p.H.KeepRunning("off")
	p.H.KeyDel("pair")
	if !p.linked() {
		if p.sock != 0 {
			p.H.SockClose(p.sock)
			p.closed()
		}
		p.state, p.why = Unlinked, ""
		p.H.StayRunning(false)
		if why != "cancelled" {
			p.why = "not linked (" + why + "): try again"
		}
	}
	if mode != "" {
		p.log("link by " + mode + " ended: " + why)
		p.legacy("link_ended", "reason", why)
	}
	p.event()
}

func (p *Plugin) linkTick(now time.Time) {
	if p.link.mode == "" {
		return
	}
	if now.After(p.link.until) {
		p.linkEnded("timeout")
		return
	}
	if p.link.mode == "qr" && !p.link.qrNext.IsZero() && !now.Before(p.link.qrNext) {
		p.nextQR(now)
	}
}

// onPairDevice: the server's pairing session (a login's first event when not linked). Answered; then the code is
// asked for, or the QR shown — never before it (asked earlier, the phone says it couldn't link the device).
func (p *Plugin) onPairDevice(now time.Time, n *Node) {
	p.send(N("iq", "to", n.Attr("from"), "id", n.Attr("id"), "type", "result"))
	if p.linked() || p.link.mode == "" {
		return
	}
	p.link.refs = p.link.refs[:0]
	for _, r := range n.Kids[0].Children("ref") {
		if d := r.Data(); len(d) > 0 {
			p.link.refs = append(p.link.refs, string(d))
		}
	}
	switch p.link.mode {
	case "qr":
		p.link.qrNext = now
		p.nextQR(now)
	case "code":
		if !p.link.asked {
			p.askCode(now)
		}
	}
}

// nextQR shows the next of the server's references as a QR (the first for a minute, the others 20 s each, as
// whatsmeow's qrchan).
func (p *Plugin) nextQR(now time.Time) {
	if len(p.link.refs) == 0 {
		p.linkEnded("timeout")
		return
	}
	ref := p.link.refs[0]
	wait := 20 * time.Second
	if p.link.qr == "" {
		wait = 60 * time.Second
	}
	p.link.refs = p.link.refs[1:]
	var noise [32]byte
	var id [36]byte
	if p.H.KeyPublic("noise", &noise) != nil || p.H.SignalIdentity(&id) != nil {
		p.linkEnded("its keys")
		return
	}
	text := "https://wa.me/settings/linked_devices#" + ref + "," + b64(noise[:]) + "," + b64(id[:32]) + "," + b64(p.link.adv) + ",9"
	n, err := p.H.QR(text, p.buf[:])
	if err != nil {
		p.linkEnded("its QR: " + err.Error())
		return
	}
	p.link.qr, p.link.qrNext = string(p.buf[:n]), now.Add(wait)
	p.legacy("qr", "png", p.link.qr)
	p.event()
}

// askCode: the companion's hello of linking by code (whatsmeow's PairPhone): an ephemeral key held by Nina, its
// public half wrapped with the code (PBKDF2-SHA256, 2<<16 iterations, on her CPU; AES-CTR).
func (p *Plugin) askCode(now time.Time) {
	p.link.asked = true
	var r [5]byte
	p.H.Random(r[:])
	raw := base32(r[:])
	var eph, noise [32]byte
	if err := p.H.KeyNew("pair", &eph); err != nil {
		p.linkEnded("its key: " + err.Error())
		return
	}
	if err := p.H.KeyPublic("noise", &noise); err != nil {
		p.linkEnded("its Noise key: " + err.Error())
		return
	}
	var salt [32]byte
	var iv [16]byte
	p.H.Random(salt[:])
	p.H.Random(iv[:])
	var key [32]byte
	if err := p.H.PBKDF2([]byte(raw), salt[:], 2<<16, key[:]); err != nil {
		p.linkEnded("pbkdf2: " + err.Error())
		return
	}
	wrapped := make([]byte, 80)
	copy(wrapped, salt[:])
	copy(wrapped[32:], iv[:])
	if err := p.H.CTR(key[:], iv[:], eph[:], wrapped[48:]); err != nil {
		p.linkEnded("aes-ctr: " + err.Error())
		return
	}
	p.link.raw = raw
	reg := N("link_code_companion_reg", "jid", p.link.phone+"@"+SrvUser, "stage", "companion_hello",
		"should_show_push_notification", "true").Add(
		N("link_code_pairing_wrapped_companion_ephemeral_pub").Raw(wrapped),
		N("companion_server_auth_key_pub").Raw(noise[:]),
		N("companion_platform_id").Say("1"),
		N("companion_platform_display").Say("Chrome (Linux)"),
		N("link_code_pairing_nonce").Raw([]byte{0}))
	p.query("md", "set", ServerJID, func(resp *Node, err string) {
		if err != "" || resp == nil {
			p.linkEnded("WhatsApp did not take the number: " + err)
			return
		}
		ref := resp.Child("link_code_companion_reg", "link_code_pairing_ref").Data()
		if len(ref) == 0 || p.link.mode != "code" {
			p.linkEnded("WhatsApp gave no pairing reference")
			return
		}
		p.link.ref = append([]byte(nil), ref...)
		p.link.code = raw[:4] + "-" + raw[4:]
		p.log("link by code: its code shown")
		p.event()
	}, reg)
}

// base32 is 5 bytes in WhatsApp's linking alphabet: 8 characters.
func base32(b []byte) string {
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	o := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		o[i] = linkingAlphabet[v&31]
		v >>= 5
	}
	return string(o)
}

// onCodeNotification: the phone took the code (link_code_companion_reg): its ephemeral key unwrapped, the key
// bundle sealed for it, the ADV secret derived, the companion's finish sent.
func (p *Plugin) onCodeNotification(n *Node) error {
	reg := n.Child("link_code_companion_reg")
	if reg == nil {
		return errors.New("no link_code_companion_reg")
	}
	if p.link.mode != "code" || p.link.ref == nil {
		return errors.New("no link by code under way")
	}
	ref := reg.Child("link_code_pairing_ref").Data()
	if string(ref) != string(p.link.ref) {
		return errors.New("another link's reference")
	}
	wrapped := reg.Child("link_code_pairing_wrapped_primary_ephemeral_pub").Data()
	primaryID := reg.Child("primary_identity_pub").Data()
	if len(wrapped) < 80 || len(primaryID) != 32 {
		return errors.New("its keys are missing")
	}
	var key, primaryEph, ephShared, idShared [32]byte
	if err := p.H.PBKDF2([]byte(p.link.raw), wrapped[:32], 2<<16, key[:]); err != nil {
		return err
	}
	if err := p.H.CTR(key[:], wrapped[32:48], wrapped[48:80], primaryEph[:]); err != nil {
		return err
	}
	if err := p.H.X25519("pair", primaryEph[:], &ephShared); err != nil {
		return err
	}
	var advRandom, kbSalt, kbKey [32]byte
	var kbNonce [12]byte
	p.H.Random(advRandom[:])
	p.H.Random(kbSalt[:])
	p.H.Random(kbNonce[:])
	if err := p.H.HKDF(kbSalt[:], ephShared[:], []byte("link_code_pairing_key_bundle_encryption_key"), kbKey[:]); err != nil {
		return err
	}
	var id [36]byte
	if err := p.H.SignalIdentity(&id); err != nil {
		return err
	}
	plain := append(append(append([]byte(nil), id[:32]...), primaryID...), advRandom[:]...)
	sealed := make([]byte, len(plain)+16)
	if _, err := p.H.SealAD(kbKey[:], kbNonce[:], plain, nil, sealed); err != nil {
		return err
	}
	bundle := append(append(append([]byte(nil), kbSalt[:]...), kbNonce[:]...), sealed...)
	if err := p.H.X25519("signal.identity", primaryID, &idShared); err != nil {
		return err
	}
	adv := make([]byte, 32)
	in := append(append(append([]byte(nil), ephShared[:]...), idShared[:]...), advRandom[:]...)
	if err := p.H.HKDF(nil, in, []byte("adv_secret"), adv); err != nil {
		return err
	}
	p.link.adv = adv
	p.H.KeyDel("pair")
	p.log("link by code: the phone took the code; its finish sent")
	p.query("md", "set", ServerJID, func(resp *Node, err string) {
		if err != "" {
			p.linkEnded("WhatsApp refused the link: " + err)
			return
		}
		p.log("link by code: WhatsApp took its finish; waiting for the phone")
	}, N("link_code_companion_reg", "jid", p.link.phone+"@"+SrvUser, "stage", "companion_finish").Add(
		N("link_code_pairing_wrapped_key_bundle").Raw(bundle),
		N("companion_identity_public").Raw(id[:32]),
		N("link_code_pairing_ref").Raw(ref)))
	return nil
}

// onPairSuccess: the phone linked it. Its identity's HMAC (with the ADV secret) and the account's signature checked,
// its own device signature made (with its Signal identity, held by Nina), its account kept, and the server answered
// with the device identity it signed. The server then restarts the stream (515): it logs in as the new device.
func (p *Plugin) onPairSuccess(now time.Time, n *Node) {
	id := n.Attr("id")
	ps := n.Kids[0]
	if err := p.pair(id, ps); err != nil {
		p.log("its link failed: " + err.Error())
		p.linkEnded("its link failed: " + err.Error())
		return
	}
	p.link = linking{}
	p.settling = true // still kept running: its first login (on a phone the person is still in WhatsApp) and its prekeys
	p.state, p.why = Connecting, ""
	p.expect = true
	p.log("linked as a device of the number ending " + last4(p.me.User))
	p.legacy("linked")
	p.event()
}

func (p *Plugin) pairError(id string, code, text string) {
	p.send(N("iq", "to", ServerJID, "type", "error", "id", id).Add(N("error", "code", code, "text", text)))
}

func (p *Plugin) pair(reqID string, ps *Node) error {
	if p.link.mode == "" || len(p.link.adv) != 32 {
		p.pairError(reqID, "500", "internal-error")
		return errors.New("no link under way")
	}
	dev := ps.Child("device")
	jid, ok := ParseJID(dev.Attr("jid"))
	if !ok || jid.User == "" {
		p.pairError(reqID, "500", "internal-error")
		return errors.New("no device id")
	}
	lid, _ := ParseJID(dev.Attr("lid"))
	container, err := p.decode(tAdvHMAC, ps.Child("device-identity").Data())
	if err != nil {
		p.pairError(reqID, "500", "internal-error")
		return err
	}
	details := container.Get("details").Bytes()
	hosted := container.Get("accountType").Str() == "HOSTED"
	msg := details
	if hosted {
		msg = append([]byte{6, 5}, details...)
	}
	var mac [32]byte
	p.H.HMAC(p.link.adv, msg, &mac)
	if string(mac[:]) != string(container.Get("HMAC").Bytes()) {
		p.pairError(reqID, "401", "hmac-mismatch")
		return errors.New("its HMAC does not match")
	}
	signed, err := p.decode(tAdvSigned, details)
	if err != nil {
		p.pairError(reqID, "500", "internal-error")
		return err
	}
	ddet := signed.Get("details").Bytes()
	info, err := p.decode(tAdvDevice, ddet)
	if err != nil {
		p.pairError(reqID, "500", "internal-error")
		return err
	}
	var me [36]byte
	if err := p.H.SignalIdentity(&me); err != nil {
		p.pairError(reqID, "500", "internal-error")
		return err
	}
	ask, asig := signed.Get("accountSignatureKey").Bytes(), signed.Get("accountSignature").Bytes()
	prefix := []byte{6, 0}
	if info.Get("deviceType").Str() == "HOSTED" {
		prefix = []byte{6, 5}
	}
	if len(ask) != 32 || len(asig) != 64 ||
		!p.H.Verify(ask, append(append(append([]byte(nil), prefix...), ddet...), me[:32]...), asig) {
		p.pairError(reqID, "401", "signature-mismatch")
		return errors.New("the account's signature does not match")
	}
	var dsig [64]byte
	dmsg := append(append(append([]byte{6, 1}, ddet...), me[:32]...), ask...)
	if err := p.H.Sign("signal.identity", dmsg, &dsig); err != nil {
		p.pairError(reqID, "500", "internal-error")
		return err
	}
	doc := jbytes(append([]byte(nil), '{'), "details", ddet)
	doc = jbytes(doc, "accountSignatureKey", ask)
	doc = jbytes(doc, "accountSignature", asig)
	doc = jbytes(doc, "deviceSignature", dsig[:])
	account, err := p.pbEncode(tAdvSigned, append(doc, '}'))
	if err != nil {
		p.pairError(reqID, "500", "internal-error")
		return err
	}
	doc = jbytes(append([]byte(nil), '{'), "details", ddet)
	doc = jbytes(doc, "accountSignature", asig)
	doc = jbytes(doc, "deviceSignature", dsig[:])
	selfSigned, err := p.pbEncode(tAdvSigned, append(doc, '}'))
	if err != nil {
		p.pairError(reqID, "500", "internal-error")
		return err
	}
	p.set.JID, p.set.LID, p.set.Account = jid.String(), "", account
	if lid.User != "" {
		p.set.LID = lid.String()
	}
	p.set.Platform, p.set.Business = ps.Child("platform").Attr("name"), ps.Child("biz").Attr("name")
	p.set.Migrated, p.set.Mapped = false, false
	p.me, p.lid = jid, lid
	p.save()
	p.remember(p.me.NonAD(), p.lid.NonAD())
	keyIndex := info.Get("keyIndex").Str()
	if keyIndex == "" {
		keyIndex = "0"
	}
	return p.send(N("iq", "to", ServerJID, "type", "result", "id", reqID).Add(
		N("pair-device-sign").Add(N("device-identity", "key-index", keyIndex).Raw(selfSigned))))
}

// Unlink removes it from the number (the phone's Linked devices loses it) and forgets everything of it: its account,
// its Signal store (a new identity at its next link), its Noise key, its own records. Her kept messages are hers.
func (p *Plugin) Unlink() error {
	if p.link.mode != "" {
		p.CancelLink()
	}
	if !p.linked() {
		return errors.New("not linked")
	}
	done := func(why string) {
		if p.sock != 0 {
			p.expect = true
			p.H.SockClose(p.sock)
			p.closed()
		}
		p.forget()
		p.stopped = false
		p.say(Unlinked, why)
		p.legacy("logged_out", "reason", "unlinked from her screen")
		p.log("unlinked")
	}
	if !p.loggedIn {
		done("unlinked here; remove it on the phone too (Linked devices), it was not connected")
		return nil
	}
	p.query("md", "set", ServerJID, func(*Node, string) { done("") },
		N("remove-companion-device", "jid", p.me.String(), "reason", "user_initiated"))
	return nil
}

// forget drops everything of the device it was.
func (p *Plugin) forget() {
	p.H.StayRunning(false) // no longer linked: no longer kept online
	if err := p.H.SignalReset(); err != nil {
		p.log("its Signal store not reset: " + err.Error())
	}
	p.H.KeyDel("noise")
	p.H.KeyDel("pair")
	p.clearStore()
	keep := settings{Server: p.set.Server, Root: p.set.Root, Version: p.set.Version}
	p.set = keep
	p.me, p.lid = JID{}, JID{}
	p.groups, p.devices, p.retries = map[string]*group{}, map[string]*devList{}, map[string]int{}
	p.names = nil // the names its messages told: forgotten with the account
	p.recent, p.jobs, p.showing, p.makings = nil, nil, nil, nil
	p.save()
}

// clearStore removes its own records (kv).
func (p *Plugin) clearStore() {
	for round := 0; round < 1000; round++ {
		n, err := p.H.KVScan("", "", 64<<8, p.buf[:])
		if err != nil || n == 0 {
			return
		}
		var keys []string
		for b := p.buf[:n]; len(b) >= 8; {
			kl := int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
			if 4+kl+4 > len(b) {
				break
			}
			k := string(b[4 : 4+kl])
			vl := int(b[4+kl])<<24 | int(b[5+kl])<<16 | int(b[6+kl])<<8 | int(b[7+kl])
			keys = append(keys, k)
			b = b[8+kl+vl:]
		}
		if len(keys) == 0 {
			return
		}
		for _, k := range keys {
			p.H.KVDel(k)
		}
	}
}

// settled: a new link's first login done and its prekeys on the server: Nina no longer kept running for it (released
// at the phone's pair-success, a phone's Nina was frozen 4 s later, the person still in WhatsApp, and its prekeys were
// never uploaded: the maintainer's Pixel, 2026-12-08). Never settling, the hold ends by itself (15 minutes).
func (p *Plugin) settled() {
	if p.settling {
		p.settling = false
		p.H.KeepRunning("off")
	}
}
