package plugin

import "time"

// Host is Nina's facilities as the module uses them (nina-live wasmplug/ABI.md). cmd/nina-communication gives the
// real ones (her imports, module "nina"); a failure is her reason as an error. Outputs go into the buffers given
// (their capacity the most wanted); a result is its length.
type Host interface {
	Log(line string)
	// KeepRunning: the app Nina runs in kept running while it waits on the person in another app (a link typed in
	// WhatsApp on the same phone: Android freezes an app out of sight); "off" releases it. An older Nina refuses: ignored.
	KeepRunning(why string)
	// StayRunning: the app Nina runs in kept online, with no time limit, for as long as it is linked (on a phone a
	// notification "Nina is online"; Android freezes an app out of sight). An older Nina refuses: ignored.
	StayRunning(on bool)
	Env(name string) string // its environment (Nina gives a module its NINA_PLUGIN_* settings)
	Now() time.Time
	ConfigGet(out []byte) (int, error)
	ConfigSet(b []byte) error
	DataGet(name string, out []byte) (int, error)
	DataSet(name string, b []byte) error
	Tell(action string, arg []byte) error
	ChatIn(msg, out []byte) (int, error)
	QR(text string, out []byte) (int, error)
	HTTPStart(req []byte) (uint32, error)
	HTTPCancel(id uint32)

	Random(b []byte)
	MD5(in []byte, out *[16]byte)
	SHA256(in []byte, out *[32]byte)
	HMAC(key, in []byte, out *[32]byte)
	HKDF(salt, ikm, info, out []byte) error
	PBKDF2(pass, salt []byte, iterations int, out []byte) error
	SealAD(key, nonce, plain, ad, out []byte) (int, error)
	CTR(key, iv, in, out []byte) error
	KeyNew(name string, pub *[32]byte) error
	KeyPublic(name string, pub *[32]byte) error
	KeyDel(name string) error
	X25519(name string, peer []byte, out *[32]byte) error
	Sign(name string, msg []byte, sig *[64]byte) error
	Verify(pub, msg, sig []byte) bool

	KVGet(key string, out []byte) (int, error)
	KVSet(key string, val []byte) error
	KVDel(key string) error
	KVScan(prefix, from string, flags uint32, out []byte) (int, error)

	SockOpen(spec []byte) (uint32, error)
	SockSend(id uint32, payload []byte) error
	SockClose(id uint32)
	NoiseHello(id uint32, hello, out []byte) (int, error)
	NoiseFinish(id uint32, payload, out []byte) (int, error)
	ProtoSchema(fdset []byte) error
	ProtoDecode(typ string, b, out []byte) (int, error)
	ProtoEncode(typ string, doc, out []byte) (int, error)

	SignalIdentity(out *[36]byte) error
	SignalPrekeys(count int, out []byte) (int, error)
	SignalBundle(addr string, bundle []byte) error
	SignalEncrypt(addr string, plain, out []byte) (typ, n int, err error)
	SignalDecrypt(addr string, typ int, sealed, out []byte) (int, error)
	SignalGroupKey(group, sender string, out []byte) (int, error)
	SignalGroupProcess(group, sender string, skdm []byte) error
	SignalGroupEncrypt(group, sender string, plain, out []byte) (int, error)
	SignalGroupDecrypt(group, sender string, sealed, out []byte) (int, error)
	SignalForget(addr string) error
	SignalImport() (int, error)
	SignalReset() error
}

// Kinds of Recv's events (nina_recv).
const (
	RecvOpen    = 1 // a socket open: our Noise ephemeral key
	RecvFrame   = 2 // a frame: before the Noise channel is open its bytes, then a node's JSON
	RecvClosed  = 3 // closed (why)
	RecvRefused = 4 // a frame larger than the in-buffer (why)
	RecvAnswer  = 5 // an http_start request's answer: "STATUS\n" + body
	RecvFailed  = 6 // an http_start request failed
)
