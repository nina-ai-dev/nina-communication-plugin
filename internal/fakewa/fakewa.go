// Package fakewa is a WhatsApp Web server for the module's tests, built from whatsmeow's own pieces (its Noise
// handshake as the responder, its binary codec, its protobuf messages; go.mau.fi/whatsmeow, MPL-2.0, NOTICE) and a
// certificate chain of its own root. It answers the routine requests itself (prekey counts and uploads, usync,
// bundles, groups, pings, acks) and hands every other node to the test. It never touches WhatsApp's servers.
package fakewa

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"go.mau.fi/libsignal/ecc"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waCert"
	"go.mau.fi/whatsmeow/proto/waWa6"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Bundle is a device's prekey bundle as the server gives it.
type Bundle struct {
	Reg      uint32
	Identity [32]byte
	SignedID uint32
	Signed   [32]byte
	Sig      [64]byte
	PrekeyID uint32 // 0: none
	Prekey   [32]byte
}

// Group is a group as the server knows it.
type Group struct {
	JID        types.JID
	Subject    string
	Addressing string // "lid" or ""
	Members    []types.JID
}

// Server is the fake. Its exported maps are the test's to fill (under Mu).
type Server struct {
	URL     string // its websocket (ws://…/ws/chat)
	RootHex string // its certificates' root key (the module's "root" setting)

	Mu       sync.Mutex
	Devices  map[string][]uint16 // a user (non-AD JID text) → its devices
	LIDs     map[string]string   // a number (user) → its LID (user)
	Bundles  map[string]*Bundle  // a device (JID text) → its bundle
	Groups   map[string]*Group
	Uploaded *Bundle         // the module's keys, as it registered and uploaded them
	Prekeys  []Prekey        // its uploaded one-time prekeys, unused
	Seen     []string        // every node's tag and its first child's (or xmlns), in order: "iq/count"
	Removed  []string        // devices removed (remove-companion-device)
	Private  map[string]bool // people (non-AD JID text) whose privacy settings refuse being added to a group
	Created  []*Group        // groups made (w:g2 create), in order

	t     testing.TB
	srv   *httptest.Server
	conns chan *Conn
	root  *ecc.ECKeyPair
	inter *ecc.ECKeyPair
}

// Prekey is a one-time prekey the module uploaded.
type Prekey struct {
	ID  uint32
	Pub [32]byte
}

// New starts a fake server.
func New(t testing.TB) *Server {
	s := &Server{t: t, Devices: map[string][]uint16{}, LIDs: map[string]string{}, Bundles: map[string]*Bundle{},
		Groups: map[string]*Group{}, Private: map[string]bool{}, conns: make(chan *Conn, 8)}
	s.root, _ = ecc.GenerateKeyPair()
	s.inter, _ = ecc.GenerateKeyPair()
	rp := s.root.PublicKey().PublicKey()
	s.RootHex = hex.EncodeToString(rp[:])
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = "ws" + strings.TrimPrefix(s.srv.URL, "http") + "/ws/chat"
	t.Cleanup(s.srv.Close)
	return s
}

// Next is the next connection, its handshake done (its client payload read).
func (s *Server) Next(t testing.TB, wait time.Duration) *Conn {
	t.Helper()
	select {
	case c := <-s.conns:
		return c
	case <-time.After(wait):
		t.Fatalf("no connection in %v", wait)
		return nil
	}
}

// None: no connection comes in d.
func (s *Server) None(t testing.TB, d time.Duration) {
	t.Helper()
	select {
	case <-s.conns:
		t.Fatal("a connection came")
	case <-time.After(d):
	}
}

// Conn is one connection, its Noise channel open.
type Conn struct {
	Payload *waWa6.ClientPayload
	Static  []byte // the client's Noise static key

	s      *Server
	ws     *websocket.Conn
	wr, rd cipher.AEAD
	wn     uint32
	wmu    sync.Mutex
	in     chan *waBinary.Node
	closed chan struct{}
}

func gcm(key []byte) cipher.AEAD {
	b, _ := aes.NewCipher(key)
	a, _ := cipher.NewGCM(b)
	return a
}

func iv(n uint32) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint32(b[8:], n)
	return b
}

func (s *Server) cert(static []byte) []byte {
	now := time.Now()
	ip := s.inter.PublicKey().PublicKey()
	idet, _ := proto.Marshal(&waCert.CertChain_NoiseCertificate_Details{Serial: proto.Uint32(1), IssuerSerial: proto.Uint32(0),
		Key: ip[:], NotBefore: proto.Uint64(uint64(now.Add(-time.Hour).Unix())), NotAfter: proto.Uint64(uint64(now.Add(time.Hour).Unix()))})
	isig := ecc.CalculateSignature(s.root.PrivateKey(), idet)
	ldet, _ := proto.Marshal(&waCert.CertChain_NoiseCertificate_Details{Serial: proto.Uint32(2), IssuerSerial: proto.Uint32(1),
		Key: static, NotBefore: proto.Uint64(uint64(now.Add(-time.Hour).Unix())), NotAfter: proto.Uint64(uint64(now.Add(time.Hour).Unix()))})
	lsig := ecc.CalculateSignature(s.inter.PrivateKey(), ldet)
	b, _ := proto.Marshal(&waCert.CertChain{Intermediate: &waCert.CertChain_NoiseCertificate{Details: idet, Signature: isig[:]},
		Leaf: &waCert.CertChain_NoiseCertificate{Details: ldet, Signature: lsig[:]}})
	return b
}

func (s *Server) serve(w http.ResponseWriter, req *http.Request) {
	ws, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, req, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	var pending []byte
	first := true
	read := func() []byte {
		for len(pending) < 3 || len(pending) < 3+int(pending[0])<<16|int(pending[1])<<8|int(pending[2]) {
			_, b, err := ws.ReadMessage()
			if err != nil {
				return nil
			}
			if first {
				b, first = bytes.TrimPrefix(b, socket.WAConnHeader), false
			}
			pending = append(pending, b...)
		}
		n := int(pending[0])<<16 | int(pending[1])<<8 | int(pending[2])
		f := pending[3 : 3+n]
		pending = pending[3+n:]
		return f
	}
	frame := func(b []byte) []byte {
		return append([]byte{byte(len(b) >> 16), byte(len(b) >> 8), byte(len(b))}, b...)
	}
	var hm waWa6.HandshakeMessage
	if proto.Unmarshal(read(), &hm) != nil {
		return
	}
	ce := [32]byte(hm.GetClientHello().GetEphemeral())
	x := ecdh.X25519()
	eph, _ := x.GenerateKey(rand.Reader)
	stat, _ := x.GenerateKey(rand.Reader)
	se := [32]byte(eph.PublicKey().Bytes())
	nh := socket.NewNoiseHandshake()
	nh.Start(socket.NoiseStartPattern, socket.WAConnHeader)
	nh.Authenticate(ce[:])
	nh.Authenticate(se[:])
	nh.MixSharedSecretIntoKey([32]byte(eph.Bytes()), ce)
	st := nh.Encrypt(stat.PublicKey().Bytes())
	nh.MixSharedSecretIntoKey([32]byte(stat.Bytes()), ce)
	pl := nh.Encrypt(s.cert(stat.PublicKey().Bytes()))
	b, _ := proto.Marshal(&waWa6.HandshakeMessage{ServerHello: &waWa6.HandshakeMessage_ServerHello{Ephemeral: se[:], Static: st, Payload: pl}})
	ws.WriteMessage(websocket.BinaryMessage, frame(b))
	hm.Reset()
	if proto.Unmarshal(read(), &hm) != nil {
		return
	}
	cs, err := nh.Decrypt(hm.GetClientFinish().GetStatic())
	if err != nil {
		s.t.Errorf("fakewa: its static key: %v", err)
		return
	}
	nh.MixSharedSecretIntoKey([32]byte(eph.Bytes()), [32]byte(cs))
	pb, err := nh.Decrypt(hm.GetClientFinish().GetPayload())
	if err != nil {
		s.t.Errorf("fakewa: its payload: %v", err)
		return
	}
	var cp waWa6.ClientPayload
	if err := proto.Unmarshal(pb, &cp); err != nil {
		s.t.Errorf("fakewa: its payload: %v", err)
		return
	}
	salt := reflect.ValueOf(nh).Elem().FieldByName("salt").Bytes()
	keys, _ := hkdf.Key(sha256.New, nil, salt, "", 64)
	c := &Conn{Payload: &cp, Static: cs, s: s, ws: ws, rd: gcm(keys[:32]), wr: gcm(keys[32:]),
		in: make(chan *waBinary.Node, 64), closed: make(chan struct{})}
	defer close(c.closed)
	s.conns <- c
	var rn uint32
	for {
		f := read()
		if f == nil {
			return
		}
		p, err := c.rd.Open(nil, iv(rn), f, nil)
		rn++
		if err != nil {
			s.t.Errorf("fakewa: a frame: %v", err)
			return
		}
		n, err := waBinary.Unmarshal(p[1:])
		if err != nil {
			s.t.Errorf("fakewa: a node: %v", err)
			return
		}
		s.Mu.Lock()
		s.Seen = append(s.Seen, tagOf(n))
		s.Mu.Unlock()
		if !s.routine(c, n) {
			c.in <- n
		}
	}
}

func tagOf(n *waBinary.Node) string {
	t := n.Tag
	if kids := n.GetChildren(); len(kids) > 0 {
		t += "/" + kids[0].Tag
	} else if x, ok := n.Attrs["xmlns"].(string); ok {
		t += "/" + x
	}
	return t
}

// Send writes a node to the client.
func (c *Conn) Send(n waBinary.Node) {
	b, err := waBinary.Marshal(n)
	if err != nil {
		c.s.t.Errorf("fakewa: marshal: %v", err)
		return
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	sealed := c.wr.Seal(nil, iv(c.wn), b, nil)
	c.wn++
	c.ws.WriteMessage(websocket.BinaryMessage, append([]byte{byte(len(sealed) >> 16), byte(len(sealed) >> 8), byte(len(sealed))}, sealed...))
}

// Close closes it (the network's end).
func (c *Conn) Close() {
	c.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1001, "going away"), time.Now().Add(time.Second))
	c.ws.Close()
}

// Closed: the connection is gone.
func (c *Conn) Closed() <-chan struct{} { return c.closed }

// Expect reads nodes until one matches (the others dropped).
func (c *Conn) Expect(t testing.TB, wait time.Duration, what string, match func(*waBinary.Node) bool) *waBinary.Node {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case n := <-c.in:
			if match(n) {
				return n
			}
		case <-deadline:
			t.Fatalf("fakewa: no %s in %v", what, wait)
			return nil
		}
	}
}

// Never: no node that matches comes in d (other nodes are let go).
func (c *Conn) Never(t testing.TB, d time.Duration, what string, match func(*waBinary.Node) bool) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case n := <-c.in:
			if match(n) {
				t.Errorf("fakewa: %s came: %s", what, n.String())
				return
			}
		case <-deadline:
			return
		}
	}
}

// Quiet: no node (besides routine ones) comes in d.
func (c *Conn) Quiet(t testing.TB, d time.Duration) {
	t.Helper()
	select {
	case n := <-c.in:
		t.Fatalf("fakewa: a node came: %s", n.String())
	case <-time.After(d):
	}
}

// IQ: a node is an iq of xmlns whose first child has tag.
func IQ(xmlns, tag string) func(*waBinary.Node) bool {
	return func(n *waBinary.Node) bool {
		if n.Tag != "iq" || n.Attrs["xmlns"] != xmlns {
			return false
		}
		k := n.GetChildren()
		return tag == "" || len(k) > 0 && k[0].Tag == tag
	}
}

// Result answers an iq.
func (c *Conn) Result(n *waBinary.Node, content ...waBinary.Node) {
	a := waBinary.Attrs{"id": n.Attrs["id"], "type": "result", "from": types.ServerJID}
	if to, ok := n.Attrs["to"].(types.JID); ok {
		a["from"] = to
	}
	var ct any
	if len(content) > 0 {
		ct = content
	}
	c.Send(waBinary.Node{Tag: "iq", Attrs: a, Content: ct})
}

func key3(n uint32) []byte { return []byte{byte(n >> 16), byte(n >> 8), byte(n)} }

func id3(b []byte) uint32 {
	var v uint32
	for _, c := range b {
		v = v<<8 | uint32(c)
	}
	return v
}

func bytesOf(n waBinary.Node) []byte { b, _ := n.Content.([]byte); return b }

// routine answers what a WhatsApp server answers by itself; false: the test's.
func (s *Server) routine(c *Conn, n *waBinary.Node) bool {
	switch n.Tag {
	case "presence", "chatstate":
		return true
	case "message":
		c.Send(waBinary.Node{Tag: "ack", Attrs: waBinary.Attrs{"class": "message", "id": n.Attrs["id"], "from": n.Attrs["to"],
			"t": strconv.FormatInt(time.Now().Unix(), 10)}})
		return false
	}
	if n.Tag != "iq" {
		return false
	}
	xmlns, _ := n.Attrs["xmlns"].(string)
	typ, _ := n.Attrs["type"].(string)
	kids := n.GetChildren()
	first := ""
	if len(kids) > 0 {
		first = kids[0].Tag
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	switch {
	case xmlns == "w:p", xmlns == "passive":
		c.Result(n)
	case xmlns == "encrypt" && typ == "get" && first == "count":
		c.Result(n, waBinary.Node{Tag: "count", Attrs: waBinary.Attrs{"value": strconv.Itoa(len(s.Prekeys))}})
	case xmlns == "encrypt" && typ == "set":
		b := &Bundle{}
		for _, k := range kids {
			switch k.Tag {
			case "registration":
				b.Reg = binary.BigEndian.Uint32(bytesOf(k))
			case "identity":
				b.Identity = [32]byte(bytesOf(k))
			case "list":
				for _, pk := range k.GetChildren() {
					s.Prekeys = append(s.Prekeys, Prekey{ID: id3(bytesOf(pk.GetChildByTag("id"))), Pub: [32]byte(bytesOf(pk.GetChildByTag("value")))})
				}
			case "skey":
				b.SignedID = id3(bytesOf(k.GetChildByTag("id")))
				b.Signed = [32]byte(bytesOf(k.GetChildByTag("value")))
				b.Sig = [64]byte(bytesOf(k.GetChildByTag("signature")))
			}
		}
		s.Uploaded = b
		c.Result(n)
	case xmlns == "encrypt" && typ == "get" && first == "key":
		list := []waBinary.Node{}
		for _, u := range kids[0].GetChildren() {
			j, _ := u.Attrs["jid"].(types.JID)
			b := s.Bundles[j.String()]
			if b == nil {
				list = append(list, waBinary.Node{Tag: "user", Attrs: waBinary.Attrs{"jid": j},
					Content: []waBinary.Node{{Tag: "error", Attrs: waBinary.Attrs{"code": "404", "text": "item-not-found"}}}})
				continue
			}
			kk := []waBinary.Node{{Tag: "type", Content: []byte{5}}, {Tag: "identity", Content: b.Identity[:]},
				{Tag: "skey", Content: []waBinary.Node{{Tag: "id", Content: key3(b.SignedID)}, {Tag: "value", Content: b.Signed[:]}, {Tag: "signature", Content: b.Sig[:]}}}}
			if b.PrekeyID != 0 {
				kk = append(kk, waBinary.Node{Tag: "key", Content: []waBinary.Node{{Tag: "id", Content: key3(b.PrekeyID)}, {Tag: "value", Content: b.Prekey[:]}}})
			}
			reg := make([]byte, 4)
			binary.BigEndian.PutUint32(reg, b.Reg)
			list = append(list, waBinary.Node{Tag: "user", Attrs: waBinary.Attrs{"jid": j},
				Content: append([]waBinary.Node{{Tag: "registration", Content: reg}}, kk...)})
		}
		c.Result(n, waBinary.Node{Tag: "list", Content: list})
	case xmlns == "usync":
		u := kids[0]
		wantLID := false
		query := u.GetChildByTag("query")
		for _, q := range query.GetChildren() {
			if q.Tag == "lid" {
				wantLID = true
			}
		}
		var users []waBinary.Node
		ulist := u.GetChildByTag("list")
		for _, l := range ulist.GetChildren() {
			j, _ := l.Attrs["jid"].(types.JID)
			var devs []waBinary.Node
			for _, d := range s.Devices[j.ToNonAD().String()] {
				devs = append(devs, waBinary.Node{Tag: "device", Attrs: waBinary.Attrs{"id": strconv.Itoa(int(d))}})
			}
			content := []waBinary.Node{{Tag: "devices", Content: []waBinary.Node{{Tag: "device-list", Content: devs}}}}
			if wantLID {
				if lid := s.LIDs[j.User]; lid != "" && j.Server == types.DefaultUserServer {
					content = append(content, waBinary.Node{Tag: "lid", Attrs: waBinary.Attrs{"val": types.NewJID(lid, types.HiddenUserServer)}})
				}
			}
			users = append(users, waBinary.Node{Tag: "user", Attrs: waBinary.Attrs{"jid": j}, Content: content})
		}
		c.Result(n, waBinary.Node{Tag: "usync", Content: []waBinary.Node{{Tag: "list", Content: users}}})
	case xmlns == "w:g2" && first == "query":
		to, _ := n.Attrs["to"].(types.JID)
		g := s.Groups[to.String()]
		if g == nil {
			c.Send(waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"id": n.Attrs["id"], "type": "error", "from": to},
				Content: []waBinary.Node{{Tag: "error", Attrs: waBinary.Attrs{"code": "404", "text": "item-not-found"}}}})
			return true
		}
		c.Result(n, groupNode(g))
	case xmlns == "w:g2" && typ == "set" && first == "create": // a group made, as WhatsApp answers whatsmeow's CreateGroup
		g := &Group{JID: types.NewJID(fmt.Sprintf("1203000000000%05d", len(s.Created)+100), types.GroupServer), Subject: fmt.Sprint(kids[0].Attrs["subject"])}
		var ps []waBinary.Node
		for _, p := range kids[0].GetChildren() {
			j, _ := p.Attrs["jid"].(types.JID)
			a := waBinary.Attrs{"jid": j}
			if s.Private[j.ToNonAD().String()] {
				a["error"] = "403"
				ps = append(ps, waBinary.Node{Tag: "participant", Attrs: a, Content: []waBinary.Node{{Tag: "add_request",
					Attrs: waBinary.Attrs{"code": "AR1", "expiration": "1900000000"}}}})
				continue
			}
			g.Members = append(g.Members, j)
			ps = append(ps, waBinary.Node{Tag: "participant", Attrs: a})
		}
		s.Created = append(s.Created, g)
		s.Groups[g.JID.String()] = g
		c.Result(n, waBinary.Node{Tag: "group", Attrs: waBinary.Attrs{"id": g.JID.User, "subject": g.Subject}, Content: ps})
	case xmlns == "w:g2" && typ == "get" && first == "invite":
		to, _ := n.Attrs["to"].(types.JID)
		if s.Groups[to.String()] == nil {
			c.Send(waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"id": n.Attrs["id"], "type": "error", "from": to},
				Content: []waBinary.Node{{Tag: "error", Attrs: waBinary.Attrs{"code": "404", "text": "item-not-found"}}}})
			return true
		}
		c.Result(n, waBinary.Node{Tag: "invite", Attrs: waBinary.Attrs{"code": "INV" + to.User}})
	case xmlns == "w:g2" && first == "participating":
		var gs []waBinary.Node
		for _, g := range s.Groups {
			gs = append(gs, groupNode(g))
		}
		c.Result(n, waBinary.Node{Tag: "groups", Content: gs})
	case xmlns == "md" && first == "remove-companion-device":
		j, _ := kids[0].Attrs["jid"].(types.JID)
		s.Removed = append(s.Removed, j.String())
		c.Result(n)
	default:
		return false
	}
	return true
}

func groupNode(g *Group) waBinary.Node {
	var ps []waBinary.Node
	for _, m := range g.Members {
		ps = append(ps, waBinary.Node{Tag: "participant", Attrs: waBinary.Attrs{"jid": m}})
	}
	a := waBinary.Attrs{"id": g.JID.User, "subject": g.Subject}
	if g.Addressing != "" {
		a["addressing_mode"] = g.Addressing
	}
	return waBinary.Node{Tag: "group", Attrs: a, Content: ps}
}
