package moduletest

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mau.fi/libsignal/ecc"
	"go.mau.fi/libsignal/groups"
	"go.mau.fi/libsignal/keys/identity"
	"go.mau.fi/libsignal/keys/prekey"
	"go.mau.fi/libsignal/protocol"
	"go.mau.fi/libsignal/session"
	"go.mau.fi/libsignal/util/optional"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"

	"github.com/nina-ai-dev/nina-live/wasmplug"

	"github.com/nina-ai-dev/nina-communication-plugin/internal/fakewa"
)

// The numbers and ids of these tests are made up (no real number, no real server).
var (
	herPN   = types.NewJID("100000000001", types.DefaultUserServer)
	herLID  = types.NewJID("200000000001", types.HiddenUserServer)
	adaPN   = types.NewJID("100000000002", types.DefaultUserServer)
	adaLID  = types.NewJID("200000000002", types.HiddenUserServer)
	club    = types.NewJID("120300000000000001", types.GroupServer)
	herDev  = uint8(7)
	waitFor = 15 * time.Second
)

var wasm []byte

// TestMain builds the module with plain Go for wasip1, as Nina loads it (NINA_TEST_WASM: a module built already, as
// CI's TinyGo build, which the release ships).
func TestMain(m *testing.M) {
	if f := os.Getenv("NINA_TEST_WASM"); f != "" {
		var err error
		if wasm, err = os.ReadFile(f); err != nil {
			panic(err)
		}
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "ncp-wasm")
	if err != nil {
		panic(err)
	}
	out := filepath.Join(dir, "nina-communication.wasm")
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", out, "../cmd/nina-communication")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		panic("building the module: " + err.Error())
	}
	if wasm, err = os.ReadFile(out); err != nil {
		panic(err)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// nina is the module loaded by Nina's own loader (nina-live wasmplug), her chat layer and screens recorded.
type nina struct {
	p    *wasmplug.Plugin
	data string
	mu   sync.Mutex
	in   []map[string]any // chat_in
	tell []string         // tell: action + " " + arg
	log  bytes.Buffer
}

type noNet struct{}

func (noNet) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no network in these tests")
}

func (n *nina) Write(b []byte) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.log.Write(b)
}

// load starts the module on its data folder, pointed at the fake server.
func load(t *testing.T, srv *fakewa.Server, data string, env map[string]string) *nina {
	t.Helper()
	cfg := filepath.Join(data, "config")
	if _, err := os.Stat(cfg); err != nil {
		os.WriteFile(cfg, []byte(`{"server":"`+srv.URL+`","root":"`+srv.RootHex+`"}`), 0o600)
	}
	n := &nina{data: data}
	p, err := wasmplug.Load(context.Background(), wasm, wasmplug.Config{Name: "communication", Data: data, Env: env,
		Routes: []string{"/nina/answer", "/whatsapp/", "/chat/"},
		Tell: func(action string, arg []byte) error {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.tell = append(n.tell, action+" "+string(arg))
			return nil
		},
		Chat: func(msg string) (string, error) {
			var m map[string]any
			if err := json.Unmarshal([]byte(msg), &m); err != nil {
				return "", err
			}
			n.mu.Lock()
			defer n.mu.Unlock()
			n.in = append(n.in, m)
			return "answering", nil
		},
		Out: noNet{}, Log: n, Tick: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	n.p = p
	t.Cleanup(func() {
		p.Close(context.Background())
		if t.Failed() {
			t.Logf("its log:\n%s", n.logText())
		}
	})
	return n
}

func (n *nina) logText() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.log.String()
}

func (n *nina) ui(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	code, b, err := n.p.UI(context.Background(), []byte(method), []byte(path), []byte(body))
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s %s: %q: %v", method, path, b, err)
	}
	return code, m
}

func (n *nina) state(t *testing.T) map[string]any {
	t.Helper()
	_, m := n.ui(t, "GET", "/ui/state", "")
	return m
}

// until waits for its state to satisfy ok.
func (n *nina) until(t *testing.T, what string, ok func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for {
		s := n.state(t)
		if ok(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("its state never %s: %v", what, s)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// chat waits for a message given to her channel layer.
func (n *nina) chat(t *testing.T, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for time.Now().Before(deadline) {
		n.mu.Lock()
		for _, m := range n.in {
			if m["id"] == id {
				n.mu.Unlock()
				return m
			}
		}
		n.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("message %s never given to her", id)
	return nil
}

// logged waits for a line in its log.
func (n *nina) logged(t *testing.T, line string) {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for !strings.Contains(n.logText(), line) {
		if time.Now().After(deadline) {
			t.Fatalf("its log has no %q:\n%s", line, n.logText())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func child(n *waBinary.Node, tags ...string) *waBinary.Node {
	for _, tag := range tags {
		c, ok := n.GetOptionalChildByTag(tag)
		if !ok {
			return nil
		}
		n = &c
	}
	return n
}

func content(n *waBinary.Node) []byte {
	if n == nil {
		return nil
	}
	b, _ := n.Content.([]byte)
	return b
}

// toOf is a message's participant node for a device (nil: none).
func toOf(m *waBinary.Node, dev types.JID) *waBinary.Node {
	p := child(m, "participants")
	if p == nil {
		return nil
	}
	for _, to := range p.GetChildrenByTag("to") {
		if jid(&to, "jid") == dev {
			return &to
		}
	}
	return nil
}

// ad is a user's device.
func ad(j types.JID, dev uint8) types.JID { j.Device = uint16(dev); return j }

func jid(n *waBinary.Node, k string) types.JID { j, _ := n.Attrs[k].(types.JID); return j }

// phone is the primary device of the number: it links the module and signs its device identity.
type phone struct {
	ident *ecc.ECKeyPair
}

// linkByCode links the module as the phone does when the person types its code; the connection it logs in on.
func linkByCode(t *testing.T, srv *fakewa.Server, n *nina) (*fakewa.Conn, *phone) {
	t.Helper()
	if code, m := n.ui(t, "POST", "/ui/link-code", `{"phone":"+1000 0000 0001"}`); code != 200 {
		t.Fatalf("link by code: %d %v", code, m)
	}
	c := srv.Next(t, waitFor)
	reg := c.Payload.GetDevicePairingData()
	if reg == nil || c.Payload.Username != nil {
		t.Fatalf("its first payload is not a registration: %v", c.Payload)
	}
	moduleID := reg.GetEIdent()
	// CONTROL: it asks for nothing before the login's first event (asked earlier, the phone fails the link)
	c.Quiet(t, 500*time.Millisecond)
	c.Send(waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"from": types.ServerJID, "type": "set", "id": "pd-1"},
		Content: []waBinary.Node{{Tag: "pair-device", Content: []waBinary.Node{{Tag: "ref", Content: []byte("ref-1")}, {Tag: "ref", Content: []byte("ref-2")}}}}})
	c.Expect(t, waitFor, "its pair-device answer", func(x *waBinary.Node) bool { return x.Tag == "iq" && x.Attrs["id"] == "pd-1" })
	hello := c.Expect(t, waitFor, "its companion hello", fakewa.IQ("md", "link_code_companion_reg"))
	r := child(hello, "link_code_companion_reg")
	if got := jid(r, "jid").User; r.Attrs["stage"] != "companion_hello" || got != herPN.User {
		t.Errorf("its hello: stage %v, the number %q", r.Attrs["stage"], got)
	}
	wrapped := content(child(r, "link_code_pairing_wrapped_companion_ephemeral_pub"))
	if len(wrapped) != 80 || !bytes.Equal(content(child(r, "companion_server_auth_key_pub")), c.Static) {
		t.Fatalf("its hello's keys: %d bytes, its Noise key %v", len(wrapped), bytes.Equal(content(child(r, "companion_server_auth_key_pub")), c.Static))
	}
	c.Result(hello, waBinary.Node{Tag: "link_code_companion_reg", Content: []waBinary.Node{{Tag: "link_code_pairing_ref", Content: []byte("pref-1")}}})
	s := n.until(t, "shows a code", func(s map[string]any) bool { return s["code"] != nil })
	code := strings.ReplaceAll(s["code"].(string), "-", "")
	if len(code) != 8 || s["state"] != "linking" || s["linking"] != "code" {
		t.Fatalf("its code: %v", s)
	}
	// the phone, the code typed: unwraps the companion's key, wraps its own
	k, _ := pbkdf2.Key(sha256.New, code, wrapped[:32], 2<<16, 32)
	compEph := make([]byte, 32)
	cipher.NewCTR(must(aes.NewCipher(k)), wrapped[32:48]).XORKeyStream(compEph, wrapped[48:80])
	x := ecdh.X25519()
	phoneEph, _ := x.GenerateKey(rand.Reader)
	ph := &phone{}
	ph.ident, _ = ecc.GenerateKeyPair()
	ip := ph.ident.PublicKey().PublicKey()
	ipriv := ph.ident.PrivateKey().Serialize()
	salt, ivb := make([]byte, 32), make([]byte, 16)
	rand.Read(salt)
	rand.Read(ivb)
	k2, _ := pbkdf2.Key(sha256.New, code, salt, 2<<16, 32)
	enc := make([]byte, 32)
	cipher.NewCTR(must(aes.NewCipher(k2)), ivb).XORKeyStream(enc, phoneEph.PublicKey().Bytes())
	c.Send(waBinary.Node{Tag: "notification", Attrs: waBinary.Attrs{"from": types.ServerJID, "type": "link_code_companion_reg", "id": "n-1"},
		Content: []waBinary.Node{{Tag: "link_code_companion_reg", Content: []waBinary.Node{
			{Tag: "link_code_pairing_ref", Content: []byte("pref-1")},
			{Tag: "link_code_pairing_wrapped_primary_ephemeral_pub", Content: append(append(salt, ivb...), enc...)},
			{Tag: "primary_identity_pub", Content: ip[:]}}}}})
	fin := c.Expect(t, waitFor, "its companion finish", fakewa.IQ("md", "link_code_companion_reg"))
	fr := child(fin, "link_code_companion_reg")
	bundle := content(child(fr, "link_code_pairing_wrapped_key_bundle"))
	if fr.Attrs["stage"] != "companion_finish" || !bytes.Equal(content(child(fr, "companion_identity_public")), moduleID) {
		t.Fatalf("its finish: %s", fin.String())
	}
	// the phone opens the key bundle and derives the ADV secret
	pe, _ := x.NewPublicKey(compEph)
	ephShared, _ := phoneEph.ECDH(pe)
	kb, _ := hkdf.Key(sha256.New, ephShared, bundle[:32], "link_code_pairing_key_bundle_encryption_key", 32)
	g, _ := cipher.NewGCM(must(aes.NewCipher(kb)))
	plain, err := g.Open(nil, bundle[32:44], bundle[44:], nil)
	if err != nil || !bytes.Equal(plain[:32], moduleID) || !bytes.Equal(plain[32:64], ip[:]) {
		t.Fatalf("the key bundle: %v", err)
	}
	priv, _ := x.NewPrivateKey(ipriv[:])
	mp, _ := x.NewPublicKey(moduleID)
	idShared, _ := priv.ECDH(mp)
	adv, _ := hkdf.Key(sha256.New, append(append(ephShared, idShared...), plain[64:96]...), nil, "adv_secret", 32)
	c.Result(fin)
	ps := ph.pairSuccess(t, moduleID, adv, false)
	c.Send(ps)
	signed := c.Expect(t, waitFor, "its signed device identity", func(x *waBinary.Node) bool { return x.Tag == "iq" && x.Attrs["id"] == "ps-1" })
	ph.checkSigned(t, signed, moduleID)
	c.Send(waBinary.Node{Tag: "stream:error", Attrs: waBinary.Attrs{"code": "515"}})
	c.Close()
	login := srv.Next(t, waitFor)
	if login.Payload.GetUsername() != 100000000001 || login.Payload.GetDevice() != uint32(herDev) || !login.Payload.GetPassive() {
		t.Fatalf("its login: %v", login.Payload)
	}
	if !bytes.Equal(login.Static, c.Static) {
		t.Error("its Noise key changed between registration and login")
	}
	succeed(t, srv, login, n)
	return login, ph
}

// succeed logs the connection in and waits for its prekeys.
func succeed(t *testing.T, srv *fakewa.Server, c *fakewa.Conn, n *nina) {
	t.Helper()
	c.Send(waBinary.Node{Tag: "success", Attrs: waBinary.Attrs{"lid": ad(herLID, herDev), "t": "1"}})
	n.until(t, "connected", func(s map[string]any) bool { return s["state"] == "connected" })
	deadline := time.Now().Add(waitFor)
	for {
		srv.Mu.Lock()
		up := srv.Uploaded != nil && len(srv.Prekeys) > 0
		srv.Mu.Unlock()
		if up {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("its prekeys were never uploaded")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// pairSuccess is the server's pair-success: the device identity the phone signed, its HMAC with the ADV secret.
func (ph *phone) pairSuccess(t *testing.T, moduleID, adv []byte, hosted bool) waBinary.Node {
	details, _ := proto.Marshal(&waAdv.ADVDeviceIdentity{RawID: proto.Uint32(42), Timestamp: proto.Uint64(uint64(time.Now().Unix())), KeyIndex: proto.Uint32(3)})
	sig := ecc.CalculateSignature(ph.ident.PrivateKey(), append(append([]byte{6, 0}, details...), moduleID...))
	ip := ph.ident.PublicKey().PublicKey()
	sd, _ := proto.Marshal(&waAdv.ADVSignedDeviceIdentity{Details: details, AccountSignatureKey: ip[:], AccountSignature: sig[:]})
	mac := hmac.New(sha256.New, adv)
	mac.Write(sd)
	cont, _ := proto.Marshal(&waAdv.ADVSignedDeviceIdentityHMAC{Details: sd, HMAC: mac.Sum(nil)})
	return waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"from": types.ServerJID, "type": "set", "id": "ps-1"},
		Content: []waBinary.Node{{Tag: "pair-success", Content: []waBinary.Node{
			{Tag: "device", Attrs: waBinary.Attrs{"jid": ad(herPN, herDev), "lid": ad(herLID, herDev)}},
			{Tag: "platform", Attrs: waBinary.Attrs{"name": "android"}},
			{Tag: "device-identity", Content: cont}}}}}
}

// checkSigned: its answer carries its own signature of the device identity, made with its Signal identity.
func (ph *phone) checkSigned(t *testing.T, signed *waBinary.Node, moduleID []byte) {
	t.Helper()
	di := child(signed, "pair-device-sign", "device-identity")
	if di == nil || di.Attrs["key-index"] != "3" {
		t.Fatalf("its answer: %s", signed.String())
	}
	var s waAdv.ADVSignedDeviceIdentity
	if err := proto.Unmarshal(content(di), &s); err != nil || s.AccountSignatureKey != nil {
		t.Fatalf("its signed identity: %v (the account's key sent back: %v)", err, s.AccountSignatureKey != nil)
	}
	ip := ph.ident.PublicKey().PublicKey()
	msg := append(append(append([]byte{6, 1}, s.Details...), moduleID...), ip[:]...)
	if !ecc.VerifySignature(ecc.NewDjbECPublicKey([32]byte(moduleID)), msg, [64]byte(s.DeviceSignature)) {
		t.Error("its device signature does not verify with its identity")
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// peer is a person writing to her: a whatsmeow store's device (in a test SQLite) as a plain Signal party.
type peer struct {
	dev  *store.Device
	addr *protocol.SignalAddress // her, as the peer addresses her device
	ctx  context.Context
}

func newPeer(t *testing.T, srv *fakewa.Server, who types.JID) *peer {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "peer.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctr := sqlstore.NewWithDB(db, "sqlite3", waLog.Noop)
	ctx := context.Background()
	if err := ctr.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	d := ctr.NewDevice()
	d.ID = &who
	d.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := d.Save(ctx); err != nil {
		t.Fatal(err)
	}
	return &peer{dev: d, ctx: ctx, addr: ad(herLID, herDev).SignalAddress()}
}

// session begins a session with her device from the keys it uploaded.
func (pr *peer) session(t *testing.T, srv *fakewa.Server) {
	t.Helper()
	srv.Mu.Lock()
	up, pk := *srv.Uploaded, srv.Prekeys[0]
	srv.Prekeys = srv.Prekeys[1:]
	srv.Mu.Unlock()
	b := prekey.NewBundle(up.Reg, uint32(herDev), optional.NewOptionalUint32(pk.ID), up.SignedID, ecc.NewDjbECPublicKey(pk.Pub),
		ecc.NewDjbECPublicKey(up.Signed), up.Sig, identity.NewKey(ecc.NewDjbECPublicKey(up.Identity)))
	if err := session.NewBuilderFromSignal(pr.dev, pr.addr, store.SignalProtobufSerializer).ProcessBundle(pr.ctx, b); err != nil {
		t.Fatal(err)
	}
}

func pad(b []byte) []byte { return append(append([]byte(nil), b...), 3, 3, 3) }

func unpad(b []byte) []byte { return b[:len(b)-int(b[len(b)-1])] }

// seal encrypts a message to her device: its enc node.
func (pr *peer) seal(t *testing.T, m *waE2E.Message) waBinary.Node {
	t.Helper()
	plain, _ := proto.Marshal(m)
	c := session.NewCipher(session.NewBuilderFromSignal(pr.dev, pr.addr, store.SignalProtobufSerializer), pr.addr)
	msg, err := c.Encrypt(pr.ctx, pad(plain))
	if err != nil {
		t.Fatal(err)
	}
	typ := "msg"
	if msg.Type() == protocol.PREKEY_TYPE {
		typ = "pkmsg"
	}
	return waBinary.Node{Tag: "enc", Attrs: waBinary.Attrs{"v": "2", "type": typ}, Content: msg.Serialize()}
}

// open decrypts her message to the peer.
func (pr *peer) open(t *testing.T, enc *waBinary.Node) *waE2E.Message {
	t.Helper()
	c := session.NewCipher(session.NewBuilderFromSignal(pr.dev, pr.addr, store.SignalProtobufSerializer), pr.addr)
	var plain []byte
	var err error
	switch enc.Attrs["type"] {
	case "msg":
		var m *protocol.SignalMessage
		if m, err = protocol.NewSignalMessageFromBytes(content(enc), store.SignalProtobufSerializer.SignalMessage); err == nil {
			plain, err = c.Decrypt(pr.ctx, m)
		}
	case "pkmsg":
		var m *protocol.PreKeySignalMessage
		if m, err = protocol.NewPreKeySignalMessageFromBytes(content(enc), store.SignalProtobufSerializer.PreKeySignalMessage, store.SignalProtobufSerializer.SignalMessage); err == nil {
			plain, err = c.DecryptMessage(pr.ctx, m)
		}
	default:
		t.Fatalf("an enc of type %v", enc.Attrs["type"])
	}
	if err != nil {
		t.Fatalf("her message does not open: %v", err)
	}
	var m waE2E.Message
	if err := proto.Unmarshal(unpad(plain), &m); err != nil {
		t.Fatal(err)
	}
	return &m
}

func (n *nina) has(action, part string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, l := range n.tell {
		if strings.HasPrefix(l, action+" ") && strings.Contains(l, part) {
			return true
		}
	}
	return false
}

// Linking by code: the module waits for the login's first event before asking for the code, shows the code, does
// the companion's side of the exchange with her held keys, checks the account's signature and signs its own device
// identity with its Signal identity; logs in as the new device after the server's restart, uploads its prekeys.
// Then a person's direct message reaches her channel layer (chat_in, a delivery receipt), her answer goes back
// sealed for the person's device (a pkmsg's session continued), a group message naming her arrives with its mention
// and the group's name, the server's close is waited out and the connection made again, and unlink removes the
// device and forgets its identity (a new one at the next link).
func TestLinkByCodeThenMessagesReconnectAndUnlink(t *testing.T) {
	srv := fakewa.New(t)
	srv.Mu.Lock()
	srv.Devices[adaLID.String()] = []uint16{0}
	srv.Devices[herLID.String()] = []uint16{0, uint16(herDev)} // its own account: the phone, and itself
	srv.Groups[club.String()] = &fakewa.Group{JID: club, Subject: "Book club", Addressing: "lid", Members: []types.JID{herLID, adaLID}}
	srv.Mu.Unlock()
	n := load(t, srv, t.TempDir(), map[string]string{"NINA_PLUGIN_CONFIG": `{"answer":"named","names":["nina"]}`})
	if s := n.state(t); s["state"] != "unlinked" {
		t.Fatalf("at first: %v", s)
	}
	c, _ := linkByCode(t, srv, n)
	s := n.state(t)
	if s["number"] != "••••••••0001" || s["linked"] != true {
		t.Errorf("its card: %v", s)
	}
	if !n.has("plugin_event", `"wa_status"`) || !n.has("chat_set", `"answering":true`) || !n.has("chat_set", `"names":"nina"`) {
		t.Errorf("its events and old settings: %v", n.tell)
	}

	// the phone: its keys on the server (the module fetches them to send it a copy of hers)
	ph := newPeer(t, srv, ad(herLID, 0))
	pks, err := ph.dev.PreKeys.GetOrGenPreKeys(ph.ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	srv.Mu.Lock()
	srv.Bundles[herLID.String()] = &fakewa.Bundle{Reg: ph.dev.RegistrationID, Identity: *ph.dev.IdentityKey.Pub,
		SignedID: ph.dev.SignedPreKey.KeyID, Signed: *ph.dev.SignedPreKey.Pub, Sig: *ph.dev.SignedPreKey.Signature,
		PrekeyID: pks[0].KeyID, Prekey: *pks[0].Pub}
	srv.Mu.Unlock()

	// a direct message
	ada := newPeer(t, srv, ad(adaLID, 0))
	ada.session(t, srv)
	c.Send(waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"from": adaPN, "sender_lid": adaLID, "id": "M1", "t": "1700000000",
		"notify": "Ada", "type": "text"}, Content: []waBinary.Node{ada.seal(t, &waE2E.Message{Conversation: proto.String("are you there?")})}})
	m := n.chat(t, "M1")
	n.logged(t, "a direct message (pkmsg): given to her: answering") // never its words or who
	if m["reply_to_her"] != nil {
		t.Errorf("a reply flag from the module (her channel layer finds replies to her answers): %v", m)
	}
	srv.Mu.Lock()
	for _, tag := range srv.Seen { // no name given (a linked number's): no presence, which would rename the number
		if strings.HasPrefix(tag, "presence") {
			t.Errorf("a presence with a name it was not given: %v", srv.Seen)
			break
		}
	}
	srv.Mu.Unlock()
	if m["chat"] != adaPN.String() || m["kind"] != "direct" || m["text"] != "are you there?" || m["from"] != "Ada" || m["chat_name"] != "Ada" {
		t.Errorf("her message: %v", m)
	}
	c.Expect(t, waitFor, "its receipt", func(x *waBinary.Node) bool { return x.Tag == "receipt" && x.Attrs["id"] == "M1" })

	// her answer
	code, ans := n.ui(t, "POST", "/chat/send", `{"chat":"`+adaPN.String()+`","text":"I am."}`)
	if code != 200 || ans["id"] == nil {
		t.Fatalf("send: %d %v", code, ans)
	}
	sent := c.Expect(t, waitFor, "her answer", func(x *waBinary.Node) bool { return x.Tag == "message" })
	if sent.Attrs["id"] != ans["id"] || jid(sent, "to") != adaLID || jid(sent, "peer_recipient_pn") != adaPN {
		t.Errorf("her answer's node: %s", sent.String())
	}
	to, toPhone := toOf(sent, ad(adaLID, 0)), toOf(sent, ad(herLID, 0))
	if to == nil || toPhone == nil || toOf(sent, ad(herLID, herDev)) != nil || child(sent, "device-identity") == nil {
		t.Fatalf("her answer's participants (Ada's device, the phone, not itself; its identity for a first message): %s", sent.String())
	}
	if got := ada.open(t, child(to, "enc")); got.GetConversation() != "I am." {
		t.Errorf("her answer opened: %v", got)
	}
	// the phone's copy: a session begun from its fetched keys, the message as sent to Ada
	if child(toPhone, "enc").Attrs["type"] != "pkmsg" {
		t.Errorf("the phone's copy: %v", child(toPhone, "enc").Attrs)
	}
	if dsm := ph.open(t, child(toPhone, "enc")).GetDeviceSentMessage(); dsm.GetDestinationJID() != adaLID.String() || dsm.GetMessage().GetConversation() != "I am." {
		t.Errorf("the phone's copy opened: %v", dsm)
	}

	// the person writes in the number's own chat ("Message yourself") from the phone: hers to answer, with her prefix
	c.Send(waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"from": herPN, "id": "S1", "t": "1700000003", "notify": "Grace Hopper", "type": "text"},
		Content: []waBinary.Node{ph.seal(t, &waE2E.Message{DeviceSentMessage: &waE2E.DeviceSentMessage{DestinationJID: proto.String(herPN.String()),
			Message: &waE2E.Message{Conversation: proto.String("remind me at five")}}})}})
	if m := n.chat(t, "S1"); m["chat"] != herPN.String() || m["chat_name"] != "self" || m["kind"] != "direct" || m["me"] != nil || m["self"] != true || m["text"] != "remind me at five" {
		t.Errorf("her own chat's message: %v", m)
	}
	c.Expect(t, waitFor, "its receipt", func(x *waBinary.Node) bool {
		return x.Tag == "receipt" && x.Attrs["id"] == "S1" && x.Attrs["type"] == "sender"
	})
	// the account's name, as its own message carries it (Grace Hopper): her one word in a group, given to her channel layer
	if !n.has("chat_set", `"names":"Grace"`) {
		t.Error("the account's name not given to her channel layer")
	}
	code, ans = n.ui(t, "POST", "/chat/send", `{"chat":"`+herPN.String()+`","text":"At five."}`)
	if code != 200 {
		t.Fatalf("send to her own chat: %v", ans)
	}
	self := c.Expect(t, waitFor, "her answer in her own chat", func(x *waBinary.Node) bool { return x.Tag == "message" && x.Attrs["id"] == ans["id"] })
	if dsm := ph.open(t, child(toOf(self, ad(herLID, 0)), "enc")).GetDeviceSentMessage(); dsm.GetMessage().GetConversation() != "Nina: At five." {
		t.Errorf("her answer in her own chat: %v", dsm)
	}
	if code, _ := n.ui(t, "POST", "/chat/typing", `{"chat":"`+adaPN.String()+`"}`); code != 200 {
		t.Errorf("typing: %d", code)
	}

	// a group message naming her: its sender key, then its text
	sk := protocol.NewSenderKeyName(club.String(), ad(adaLID, 0).SignalAddress())
	gb := groups.NewGroupSessionBuilder(ada.dev, store.SignalProtobufSerializer)
	skdm, err := gb.Create(ada.ctx, sk)
	if err != nil {
		t.Fatal(err)
	}
	gmsg, _ := proto.Marshal(&waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("@her what do we read next?"),
		ContextInfo: &waE2E.ContextInfo{MentionedJID: []string{herPN.String()}}}})
	sealed, err := groups.NewGroupCipher(gb, sk, ada.dev).Encrypt(ada.ctx, pad(gmsg))
	if err != nil {
		t.Fatal(err)
	}
	c.Send(waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"from": club, "participant": adaLID, "participant_pn": adaPN,
		"addressing_mode": "lid", "id": "G1", "t": "1700000001", "notify": "Ada", "type": "text"},
		Content: []waBinary.Node{
			ada.seal(t, &waE2E.Message{SenderKeyDistributionMessage: &waE2E.SenderKeyDistributionMessage{GroupID: proto.String(club.String()), AxolotlSenderKeyDistributionMessage: skdm.Serialize()}}),
			{Tag: "enc", Attrs: waBinary.Attrs{"v": "2", "type": "skmsg"}, Content: sealed.SignedSerialize()}}})
	g := n.chat(t, "G1")
	n.logged(t, "a group message (msg,skmsg): given to her: answering") // each message a line in her log: its kind, what became of it
	if g["chat"] != club.String() || g["kind"] != "group" || g["mentions_her"] != true || g["chat_name"] != "Book club" || g["sender"] != adaPN.String() {
		t.Errorf("the group's message: %v", g)
	}
	// her book (nina-live chat/book.go): the group's members by their number and the name they write under; never
	// itself. CONTROL: a group it is not in has no members to give.
	if code, m := n.ui(t, "POST", "/chat/members", `{"group":"`+club.String()+`"}`); code != 200 ||
		fmt.Sprint(m["members"]) != "[map[id:"+adaPN.String()+" name:Ada]]" {
		t.Errorf("the group's members: %d %v", code, m)
	}
	if code, m := n.ui(t, "POST", "/chat/members", `{"group":"120300000000000009@g.us"}`); code != 400 || m["error"] == nil {
		t.Errorf("CONTROL: the members of a group it is not in: %d %v", code, m)
	}
	// her answer in the group: quoting it, sealed with her sender key, which Ada's device gets in its session
	code, ans = n.ui(t, "POST", "/chat/send", `{"chat":"`+club.String()+`","text":"Dune.","reply_to":"G1"}`)
	if code != 200 {
		t.Fatalf("send to the group: %d %v", code, ans)
	}
	gs := c.Expect(t, waitFor, "her group answer", func(x *waBinary.Node) bool { return x.Tag == "message" && x.Attrs["id"] == ans["id"] })
	if jid(gs, "to") != club || gs.Attrs["addressing_mode"] != "lid" || !strings.HasPrefix(gs.Attrs["phash"].(string), "2:") {
		t.Errorf("her group answer: %s", gs.String())
	}
	skm := ada.open(t, child(toOf(gs, ad(adaLID, 0)), "enc")).GetSenderKeyDistributionMessage()
	herSK := protocol.NewSenderKeyName(club.String(), ad(herLID, herDev).SignalAddress())
	dm, err := protocol.NewSenderKeyDistributionMessageFromBytes(skm.GetAxolotlSenderKeyDistributionMessage(), store.SignalProtobufSerializer.SenderKeyDistributionMessage)
	if err != nil || skm.GetGroupID() != club.String() {
		t.Fatalf("her sender key: %v %v", err, skm)
	}
	if err := gb.Process(ada.ctx, herSK, dm); err != nil {
		t.Fatal(err)
	}
	var skmsg *waBinary.Node
	for _, e := range gs.GetChildrenByTag("enc") {
		skmsg = &e
	}
	km, err := protocol.NewSenderKeyMessageFromBytes(content(skmsg), store.SignalProtobufSerializer.SenderKeyMessage)
	if err != nil {
		t.Fatal(err)
	}
	gp, err := groups.NewGroupCipher(gb, herSK, ada.dev).Decrypt(ada.ctx, km)
	if err != nil {
		t.Fatal(err)
	}
	var gm waE2E.Message
	proto.Unmarshal(unpad(gp), &gm)
	if et := gm.GetExtendedTextMessage(); et.GetText() != "Dune." || et.GetContextInfo().GetStanzaID() != "G1" ||
		et.GetContextInfo().GetQuotedMessage().GetConversation() != "@her what do we read next?" {
		t.Errorf("her group answer opened: %v", &gm)
	}

	// the network drops it: it connects again (after a wait) and logs in as the same device
	c.Close()
	n.until(t, "waits", func(s map[string]any) bool { return s["state"] == "waiting" || s["state"] == "connecting" })
	c2 := srv.Next(t, waitFor)
	if c2.Payload.GetUsername() != 100000000001 || c2.Payload.GetDevice() != uint32(herDev) {
		t.Fatalf("its login again: %v", c2.Payload)
	}
	c2.Send(waBinary.Node{Tag: "success", Attrs: waBinary.Attrs{"lid": ad(herLID, herDev), "t": "2"}})
	n.until(t, "connected again", func(s map[string]any) bool { return s["state"] == "connected" })

	// unlink: the device removed, its identity forgotten
	srv.Mu.Lock()
	oldID := srv.Uploaded.Identity
	srv.Mu.Unlock()
	if code, s := n.ui(t, "POST", "/ui/unlink", `{}`); code != 200 {
		t.Fatalf("unlink: %v", s)
	}
	n.until(t, "unlinked", func(s map[string]any) bool { return s["state"] == "unlinked" && s["linked"] == false })
	if code, m := n.ui(t, "POST", "/chat/members", `{"group":"`+club.String()+`"}`); code != 400 {
		t.Errorf("after unlink, its groups' members still given: %d %v", code, m)
	}
	srv.Mu.Lock()
	removed := append([]string(nil), srv.Removed...)
	srv.Mu.Unlock()
	if len(removed) != 1 || removed[0] != ad(herPN, herDev).String() {
		t.Errorf("the device removed: %v", removed)
	}
	cfg, _ := os.ReadFile(filepath.Join(n.data, "config"))
	if bytes.Contains(cfg, []byte(herPN.User)) {
		t.Errorf("its settings still name the number: %s", cfg)
	}
	n.ui(t, "POST", "/ui/link-qr", `{}`)
	c3 := srv.Next(t, waitFor)
	if reg := c3.Payload.GetDevicePairingData(); reg == nil || bytes.Equal(reg.GetEIdent(), oldID[:]) || bytes.Equal(c3.Static, c.Static) {
		t.Error("after unlink, its next link is not a new identity with a new Noise key")
	}
}

// Linking by QR: nothing shown before the login's first event; then its references as QR codes (PNG data URLs) on its
// card and her settings' (wa_status); a pair-success not signed with the QR's secret is refused (hmac-mismatch) and
// nothing kept; the link ends when the server closes it.
func TestLinkByQR(t *testing.T) {
	srv := fakewa.New(t)
	n := load(t, srv, t.TempDir(), nil)
	n.ui(t, "POST", "/whatsapp/link", `{}`)
	c := srv.Next(t, waitFor)
	if c.Payload.GetDevicePairingData() == nil {
		t.Fatal("not a registration")
	}
	if s := n.state(t); s["linking"] != "qr" || s["qr"] != nil {
		t.Fatalf("before the server's first event: %v", s)
	}
	c.Send(waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"from": types.ServerJID, "type": "set", "id": "pd-1"},
		Content: []waBinary.Node{{Tag: "pair-device", Content: []waBinary.Node{{Tag: "ref", Content: []byte("ref-1")}}}}})
	c.Expect(t, waitFor, "its pair-device answer", func(x *waBinary.Node) bool { return x.Tag == "iq" && x.Attrs["id"] == "pd-1" })
	s := n.until(t, "shows a QR", func(s map[string]any) bool { return s["qr"] != nil })
	if !strings.HasPrefix(s["qr"].(string), "data:image/png;base64,") || !n.has("plugin_event", `"state":"qr"`) {
		t.Errorf("its QR: %.60v", s["qr"])
	}
	ph := &phone{}
	ph.ident, _ = ecc.GenerateKeyPair()
	wrong := make([]byte, 32)
	c.Send(ph.pairSuccess(t, c.Payload.GetDevicePairingData().GetEIdent(), wrong, false))
	e := c.Expect(t, waitFor, "its refusal", func(x *waBinary.Node) bool { return x.Tag == "iq" && x.Attrs["id"] == "ps-1" })
	if e.Attrs["type"] != "error" || child(e, "error").Attrs["text"] != "hmac-mismatch" {
		t.Errorf("its refusal: %s", e.String())
	}
	n.until(t, "no longer linking", func(s map[string]any) bool { return s["linked"] == false && s["linking"] == nil })
}

// The migration: a whatsmeow store with a session a person began (and her answer in it), exported into the plugin's
// data folder (mode 600); at its first start the module takes it (Nina's signal_import: the keys never pass through
// it), logs in as the same device with the same Noise key, and the person's next message in that session opens.
func TestTheExportedStoreIsTheSameDevice(t *testing.T) {
	srv := fakewa.New(t)
	ctx := context.Background()
	oldDir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(oldDir, "whatsapp.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctr := sqlstore.NewWithDB(db, "sqlite3", waLog.Noop)
	if err := ctr.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	old := ctr.NewDevice()
	me, lid := ad(herPN, herDev), ad(herLID, herDev)
	old.ID, old.LID, old.PushName = &me, lid, "Nina"
	old.Account = &waAdv.ADVSignedDeviceIdentity{Details: []byte{8, 1}, AccountSignature: make([]byte, 64), AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64)}
	if err := old.Save(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ctr.LIDMap.PutLIDMapping(ctx, adaLID, adaPN); err != nil {
		t.Fatal(err)
	}
	pks, err := old.PreKeys.GetOrGenPreKeys(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	// Ada begins a session with the old device; it answers (whatsmeow's store, as the process plugin did)
	ada := newPeer(t, srv, ad(adaLID, 0))
	b := prekey.NewBundle(old.RegistrationID, uint32(herDev), optional.NewOptionalUint32(pks[0].KeyID), old.SignedPreKey.KeyID,
		ecc.NewDjbECPublicKey(*pks[0].Pub), ecc.NewDjbECPublicKey(*old.SignedPreKey.Pub), *old.SignedPreKey.Signature,
		identity.NewKey(ecc.NewDjbECPublicKey(*old.IdentityKey.Pub)))
	if err := session.NewBuilderFromSignal(ada.dev, ada.addr, store.SignalProtobufSerializer).ProcessBundle(ctx, b); err != nil {
		t.Fatal(err)
	}
	first := ada.seal(t, &waE2E.Message{Conversation: proto.String("hello")})
	adaAddr := ad(adaLID, 0).SignalAddress()
	oc := session.NewCipher(session.NewBuilderFromSignal(old, adaAddr, store.SignalProtobufSerializer), adaAddr)
	pm, err := protocol.NewPreKeySignalMessageFromBytes(content(&first), store.SignalProtobufSerializer.PreKeySignalMessage, store.SignalProtobufSerializer.SignalMessage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oc.DecryptMessage(ctx, pm); err != nil {
		t.Fatal(err)
	}
	reply, err := oc.Encrypt(ctx, pad([]byte{10, 2, 'h', 'i'}))
	if err != nil {
		t.Fatal(err)
	}
	ada.open(t, &waBinary.Node{Tag: "enc", Attrs: waBinary.Attrs{"type": "msg"}, Content: reply.Serialize()})

	data := t.TempDir()
	out, err := exec.Command("go", "run", "../cmd/nina-whatsapp-export", "-store", filepath.Join(oldDir, "whatsapp.db"), "-data", data).CombinedOutput()
	if err != nil {
		t.Fatalf("the exporter: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ending 0001") || strings.Contains(string(out), "priv") {
		t.Errorf("the exporter said: %s", out)
	}
	for _, f := range []string{"wire-import.jsonl", "whatsapp-import.json"} {
		st, err := os.Stat(filepath.Join(data, f))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, err, st)
		}
	}
	n := load(t, srv, data, map[string]string{"NINA_PLUGIN_CONFIG": `{"answer":"named"}`}) // a spare number's settings
	c := srv.Next(t, waitFor)
	if c.Payload.GetUsername() != 100000000001 || c.Payload.GetDevice() != uint32(herDev) || !bytes.Equal(c.Static, old.NoiseKey.Pub[:]) {
		t.Fatalf("its login as the old device: %v (its Noise key the old one: %v)", c.Payload, bytes.Equal(c.Static, old.NoiseKey.Pub[:]))
	}
	c.Send(waBinary.Node{Tag: "success", Attrs: waBinary.Attrs{"lid": lid, "t": "1"}})
	n.until(t, "connected", func(s map[string]any) bool { return s["state"] == "connected" && s["migrated"] == true })
	if _, err := os.Stat(filepath.Join(data, "wire-import.jsonl")); err == nil {
		t.Error("wire-import.jsonl is still there")
	}
	if b, _ := os.ReadFile(filepath.Join(data, "whatsapp-import.json")); len(b) != 0 {
		t.Error("whatsapp-import.json is still there")
	}
	// Ada's next message, in the session the old device had (her number known by its LID from the old store)
	next := ada.seal(t, &waE2E.Message{Conversation: proto.String("still there?")})
	if next.Attrs["type"] != "msg" {
		t.Fatalf("not a continued session: %v", next.Attrs)
	}
	c.Send(waBinary.Node{Tag: "message", Attrs: waBinary.Attrs{"from": adaPN, "id": "M9", "t": "1700000002", "notify": "Ada", "type": "text"},
		Content: []waBinary.Node{next}})
	if m := n.chat(t, "M9"); m["text"] != "still there?" || m["chat"] != adaPN.String() {
		t.Errorf("her message: %v", m)
	}
}

// A card asking its state (/ui/state, as it does when opened) gets it as the event whatsapp_state: her panel's
// plugin_call answers a card with her own state, not the module's (the maintainer's Pixel, 2026-12-09).
func TestTheCardsStateIsAnEvent(t *testing.T) {
	n := load(t, fakewa.New(t), t.TempDir(), nil)
	n.mu.Lock()
	n.tell = nil
	n.mu.Unlock()
	if n.has("plugin_event", `"whatsapp_state"`) {
		t.Fatal("CONTROL: an event before the card asked")
	}
	n.ui(t, "POST", "/ui/state", `{}`)
	if !n.has("plugin_event", `"whatsapp_state"`) || !n.has("plugin_event", `"linked":false`) {
		t.Errorf("its card not told its state: %v", n.tell)
	}
}

// Its card's groups (the maintainer, 2026-12-09: one WhatsApp card on every Nina, the plugin's): before it is
// connected none are read again; once logged in its groups are read and its card told (whatsapp_groups), with those
// her settings show (null until she says); her settings' list (whatsapp_show, by name) shows and hides them on her
// channel layer (chat_set show by chat), [] hides them all; "Read her groups again" reads them anew; a card opened
// asks for its state and is told it.
func TestItsGroupsOnHerScreen(t *testing.T) {
	srv := fakewa.New(t)
	srv.Mu.Lock()
	srv.Devices[herLID.String()] = []uint16{0, uint16(herDev)}
	srv.Groups[club.String()] = &fakewa.Group{JID: club, Subject: "Book club", Addressing: "lid", Members: []types.JID{herLID}}
	srv.Mu.Unlock()
	n := load(t, srv, t.TempDir(), nil)
	if code, m := n.ui(t, "POST", "/ui/groups-refresh", `{}`); code != 400 || m["error"] == nil {
		t.Errorf("its groups read again before it is connected: %d %v", code, m)
	}
	if code, m := n.ui(t, "POST", "/ui/groups", `{}`); code != 200 || len(m["groups"].([]any)) != 0 || m["show"] != nil || m["connected"] != false {
		t.Errorf("its groups before a link: %d %v", code, m)
	}
	n.state(t)
	if !n.has("plugin_event", `"kind":"whatsapp_state"`) {
		t.Errorf("its card, opened, not told its state: %v", n.tell)
	}
	linkByCode(t, srv, n)
	deadline := time.Now().Add(waitFor)
	for !n.has("plugin_event", `"groups":["Book club"]`) {
		if time.Now().After(deadline) {
			t.Fatalf("its card never told its groups: %v", n.tell)
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, m := n.ui(t, "POST", "/ui/groups", `{}`)
	if g, _ := m["groups"].([]any); len(g) != 1 || g[0] != "Book club" || m["show"] != nil || m["connected"] != true {
		t.Errorf("its groups: %v", m)
	}
	n.ui(t, "POST", "/whatsapp/show", `{"show":["book club"]}`)
	if !n.has("chat_set", `"show":{"`+club.String()+`":true}`) || !n.has("plugin_event", `"show":["book club"]`) {
		t.Errorf("her settings' group not shown: %v", n.tell)
	}
	if _, m := n.ui(t, "POST", "/whatsapp/shown", `{}`); len(m["show"].([]any)) != 1 {
		t.Errorf("shown: %v", m)
	}
	n.ui(t, "POST", "/whatsapp/show", `{"show":[]}`)
	if !n.has("chat_set", `"show":{"`+club.String()+`":false}`) || !n.has("plugin_event", `"show":[]`) {
		t.Errorf("none shown: %v", n.tell)
	}
	srv.Mu.Lock()
	srv.Groups["120300000000000002@g.us"] = &fakewa.Group{JID: types.NewJID("120300000000000002", types.GroupServer), Subject: "Allotment", Members: []types.JID{herLID}}
	srv.Mu.Unlock()
	if code, m := n.ui(t, "POST", "/ui/groups-refresh", `{}`); code != 200 {
		t.Fatalf("read again: %d %v", code, m)
	}
	deadline = time.Now().Add(waitFor)
	for !n.has("plugin_event", `"groups":["Allotment","Book club"]`) {
		if time.Now().After(deadline) {
			t.Fatalf("its groups read again never told: %v", n.tell)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, m := n.ui(t, "POST", "/whatsapp/info", `{}`); len(m["groups"].([]any)) != 2 {
		t.Errorf("her settings' info: %v", m)
	}
}

// A group she makes (nina-live asks only after her rules and the person's yes, naming people of her book): made with
// them, her own account not listed among them; one whose privacy settings refuse it is named, with the group's invite
// link for them. Nothing before it is connected; no subject, or more than 20 people, refused. CONTROL: a key it never
// gave has no group.
func TestAGroupSheMakes(t *testing.T) {
	srv := fakewa.New(t)
	cy := types.NewJID("100000000003", types.DefaultUserServer)
	srv.Mu.Lock()
	srv.Devices[herLID.String()] = []uint16{0, uint16(herDev)}
	srv.Private[cy.String()] = true
	srv.Mu.Unlock()
	n := load(t, srv, t.TempDir(), nil)
	if code, m := n.ui(t, "POST", "/chat/group-create", `{"subject":"Picnic","members":["`+adaPN.String()+`"]}`); code != 400 {
		t.Errorf("a group made before it is connected: %d %v", code, m)
	}
	linkByCode(t, srv, n)
	many := `"` + adaPN.String() + `"` + strings.Repeat(`,"`+adaPN.String()+`"`, 20)
	for _, body := range []string{`{"subject":"","members":["` + adaPN.String() + `"]}`, `{"subject":"Picnic","members":[]}`,
		`{"subject":"Picnic","members":[` + many + `]}`, `{"subject":"Picnic","members":["` + club.String() + `"]}`} {
		if code, m := n.ui(t, "POST", "/chat/group-create", body); code != 400 {
			t.Errorf("refused: %s: %d %v", body, code, m)
		}
	}
	code, m := n.ui(t, "POST", "/chat/group-create", `{"subject":"Picnic","members":["`+adaPN.String()+`","`+cy.String()+`","`+herPN.String()+`"]}`)
	key, _ := m["key"].(string)
	if code != 200 || key == "" {
		t.Fatalf("a group asked for: %d %v", code, m)
	}
	var st map[string]any
	deadline := time.Now().Add(waitFor)
	for {
		_, st = n.ui(t, "POST", "/chat/group", `{"key":"`+key+`"}`)
		if st["state"] != "pending" || time.Now().After(deadline) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	srv.Mu.Lock()
	created := append([]*fakewa.Group(nil), srv.Created...)
	srv.Mu.Unlock()
	if len(created) != 1 || created[0].Subject != "Picnic" || len(created[0].Members) != 1 || created[0].Members[0] != adaPN {
		t.Fatalf("the group made on the server: %+v", created)
	}
	g := created[0].JID.String()
	if st["state"] != "made" || st["group"] != g || fmt.Sprint(st["added"]) != "["+adaPN.String()+"]" ||
		fmt.Sprint(st["refused"]) != "["+cy.String()+"]" || st["link"] != "https://chat.whatsapp.com/INV"+created[0].JID.User {
		t.Errorf("the group made: %v", st)
	}
	if code, m := n.ui(t, "POST", "/chat/members", `{"group":"`+g+`"}`); code != 200 || fmt.Sprint(m["members"]) != "[map[id:"+adaPN.String()+" name:]]" {
		t.Errorf("its members, known at once: %d %v", code, m)
	}
	if code, m := n.ui(t, "POST", "/chat/group", `{"key":"nokey"}`); code != 400 {
		t.Errorf("CONTROL: a key it never gave: %d %v", code, m)
	}
}
