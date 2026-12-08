//go:build wasip1

// nina-communication: Nina's WhatsApp channel as a WASM module on her contract (nina-live wasmplug/ABI.md), loaded into
// her own process (GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared, or TinyGo's -target=wasip1
// -buildmode=c-shared). This file is the edge: her facilities (imports, module "nina") as the plugin's Host, and its
// exports over buffers made once. The plugin itself is package plugin.
package main

import (
	"errors"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"github.com/nina-ai-dev/nina-communication-plugin/plugin"
)

func main() {} // a reactor: Nina calls its exports

var (
	in  [256 << 10]byte // Nina writes a request or an event here (nina_in)
	out [64 << 10]byte  // an answer
	why [1 << 10]byte   // a facility's reason
	p   = &plugin.Plugin{H: host{}}
)

func ptr(b []byte) uint32 {
	if cap(b) == 0 {
		return 0
	}
	return uint32(uintptr(unsafe.Pointer(unsafe.SliceData(b[:1]))))
}

func sptr(s string) uint32 {
	if s == "" {
		return 0
	}
	return uint32(uintptr(unsafe.Pointer(unsafe.StringData(s))))
}

func answer(b []byte) uint64 { return uint64(ptr(out[:]))<<32 | uint64(copy(out[:], b)) }

func fail(reason string) uint64 {
	return 1<<63 | uint64(ptr(out[:]))<<32 | uint64(copy(out[:], reason))
}

//go:wasmexport nina_in
func ninaIn(n uint32) uint32 {
	if int(n) > len(in) {
		return 0
	}
	return ptr(in[:])
}

//go:wasmexport nina_start
func ninaStart() uint64 {
	if err := p.Start(); err != nil {
		return fail(err.Error())
	}
	return answer(nil)
}

//go:wasmexport nina_tick
func ninaTick(now int64) { p.Tick(time.UnixMilli(now)) }

//go:wasmexport nina_tool
func ninaTool(nlen, alen uint32) uint64 { return fail("no tools: her chat_read reads its chats") }

//go:wasmexport nina_recv
func ninaRecv(id, kind, n uint32) uint64 {
	if int(n) > len(in) {
		return answer(nil)
	}
	return answer(p.Recv(id, int(kind), in[:n]))
}

//go:wasmexport nina_ui
func ninaUI(n uint32) uint64 {
	req := in[:n]
	line := req
	for i, c := range req {
		if c == '\n' {
			line, req = req[:i], req[i+1:]
			break
		}
	}
	method, path := line, line[:0]
	for i, c := range line {
		if c == ' ' {
			method, path = line[:i], line[i+1:]
			break
		}
	}
	code, body := p.UI(string(method), string(path), req)
	o := strconv.AppendInt(out[:0], int64(code), 10)
	o = append(o, '\n')
	if len(o)+len(body) > len(out) {
		return fail("its answer is larger than its buffer")
	}
	o = append(o, body...)
	return uint64(ptr(out[:]))<<32 | uint64(len(o))
}

// Nina's facilities (those it uses).

//go:wasmimport nina log
func hostLog(p, n uint32)

//go:wasmimport nina config_get
func hostConfigGet(outP, outCap uint32) int32

//go:wasmimport nina config_set
func hostConfigSet(p, n uint32) int32

//go:wasmimport nina data_get
func hostDataGet(nameP, nameN, outP, outCap uint32) int32

//go:wasmimport nina data_set
func hostDataSet(nameP, nameN, p, n uint32) int32

//go:wasmimport nina tell
func hostTell(actP, actN, argP, argN, outP, outCap uint32) int32

//go:wasmimport nina chat_in
func hostChatIn(p, n, outP, outCap uint32) int32

//go:wasmimport nina qr
func hostQR(p, n, outP, outCap uint32) int32

//go:wasmimport nina http_start
func hostHTTPStart(reqP, reqN, outP, outCap uint32) int32

//go:wasmimport nina http_cancel
func hostHTTPCancel(id uint32) int32

//go:wasmimport nina random
func hostRandom(p, n uint32)

//go:wasmimport nina md5
func hostMD5(inP, inN, outP uint32)

//go:wasmimport nina sha256
func hostSHA256(inP, inN, outP uint32)

//go:wasmimport nina hmac_sha256
func hostHMAC(keyP, keyN, inP, inN, outP uint32)

//go:wasmimport nina hkdf_sha256
func hostHKDF(saltP, saltN, ikmP, ikmN, infoP, infoN, outP, outCap uint32) int32

//go:wasmimport nina host
func hostHost(qP, qN, outP, outCap uint32) int32

//go:wasmimport nina pbkdf2_sha256
func hostPBKDF2(passP, passN, saltP, saltN, iter, outP, outCap uint32) int32

//go:wasmimport nina aes_gcm_seal_ad
func hostSealAD(keyP, keyN, nonceP, nonceN, inP, inN, adP, adN, outP, outCap uint32) int32

//go:wasmimport nina aes_ctr
func hostCTR(keyP, keyN, ivP, ivN, inP, inN, outP, outCap uint32) int32

//go:wasmimport nina key_new
func hostKeyNew(nameP, nameN, outP, outCap uint32) int32

//go:wasmimport nina key_public
func hostKeyPublic(nameP, nameN, outP, outCap uint32) int32

//go:wasmimport nina key_del
func hostKeyDel(nameP, nameN uint32) int32

//go:wasmimport nina x25519
func hostX25519(nameP, nameN, peerP, peerN, outP, outCap uint32) int32

//go:wasmimport nina xeddsa_sign
func hostSign(nameP, nameN, msgP, msgN, outP, outCap uint32) int32

//go:wasmimport nina xeddsa_verify
func hostVerify(pubP, pubN, msgP, msgN, sigP, sigN uint32) int32

//go:wasmimport nina kv_get
func hostKVGet(keyP, keyN, outP, outCap uint32) int32

//go:wasmimport nina kv_set
func hostKVSet(keyP, keyN, valP, valN uint32) int32

//go:wasmimport nina kv_del
func hostKVDel(keyP, keyN uint32) int32

//go:wasmimport nina kv_scan
func hostKVScan(preP, preN, fromP, fromN, flags, outP, outCap uint32) int32

//go:wasmimport nina sock_open
func hostSockOpen(specP, specN, outP, outCap uint32) int32

//go:wasmimport nina sock_send
func hostSockSend(id, p, n uint32) int32

//go:wasmimport nina sock_close
func hostSockClose(id uint32) int32

//go:wasmimport nina noise_hello
func hostNoiseHello(id, p, n, outP, outCap uint32) int32

//go:wasmimport nina noise_finish
func hostNoiseFinish(id, p, n, outP, outCap uint32) int32

//go:wasmimport nina proto_schema
func hostProtoSchema(p, n, outP, outCap uint32) int32

//go:wasmimport nina proto_decode
func hostProtoDecode(tP, tN, inP, inN, outP, outCap uint32) int32

//go:wasmimport nina proto_encode
func hostProtoEncode(tP, tN, inP, inN, outP, outCap uint32) int32

//go:wasmimport nina signal_identity
func hostSigIdentity(outP, outCap uint32) int32

//go:wasmimport nina signal_prekeys
func hostSigPrekeys(count, outP, outCap uint32) int32

//go:wasmimport nina signal_bundle
func hostSigBundle(aP, aN, jP, jN, outP, outCap uint32) int32

//go:wasmimport nina signal_encrypt
func hostSigEncrypt(aP, aN, pP, pN, outP, outCap uint32) int64

//go:wasmimport nina signal_decrypt
func hostSigDecrypt(aP, aN, typ, sP, sN, outP, outCap uint32) int32

//go:wasmimport nina signal_group_key
func hostSigGroupKey(gP, gN, sP, sN, outP, outCap uint32) int32

//go:wasmimport nina signal_group_process
func hostSigGroupProcess(gP, gN, sP, sN, kP, kN, outP, outCap uint32) int32

//go:wasmimport nina signal_group_encrypt
func hostSigGroupEncrypt(gP, gN, sP, sN, pP, pN, outP, outCap uint32) int32

//go:wasmimport nina signal_group_decrypt
func hostSigGroupDecrypt(gP, gN, sP, sN, cP, cN, outP, outCap uint32) int32

//go:wasmimport nina signal_forget
func hostSigForget(aP, aN, outP, outCap uint32) int32

//go:wasmimport nina signal_import
func hostSigImport(outP, outCap uint32) int32

//go:wasmimport nina signal_reset
func hostSigReset(outP, outCap uint32) int32

type host struct{}

func n32(b []byte) uint32 { return uint32(len(b)) }

func sn(s string) uint32 { return uint32(len(s)) }

// result is a facility's length, or its reason (in the buffer it wrote into) as an error.
func result(n int32, buf []byte) (int, error) {
	if n < 0 {
		if len(buf) == 0 {
			return 0, errors.New("refused (her log says why)")
		}
		return 0, errors.New(string(buf[:min(int(-n), len(buf))]))
	}
	return int(n), nil
}

// res is a facility's result whose reason goes into why.
func res(n int32) (int, error) { return result(n, why[:]) }

func (host) Log(line string) { hostLog(sptr(line), sn(line)); runtime.KeepAlive(line) }

func (host) KeepRunning(why string) {
	q := "keep running " + why
	var o [32]byte
	hostHost(sptr(q), sn(q), ptr(o[:]), 32)
	runtime.KeepAlive(q)
}

func (host) StayRunning(on bool) {
	q := "stay running WhatsApp"
	if !on {
		q = "stay running off"
	}
	var o [32]byte
	hostHost(sptr(q), sn(q), ptr(o[:]), 32)
	runtime.KeepAlive(q)
}

func (host) Env(name string) string { v, _ := syscall.Getenv(name); return v }

func (host) Now() time.Time { return time.Now() }

func (host) ConfigGet(o []byte) (int, error) { return result(hostConfigGet(ptr(o), n32(o)), o) }

func (host) ConfigSet(b []byte) error {
	if hostConfigSet(ptr(b), n32(b)) < 0 {
		return errors.New("its settings were not kept (her log says why)")
	}
	return nil
}

func (host) DataGet(name string, o []byte) (int, error) {
	return result(hostDataGet(sptr(name), sn(name), ptr(o), n32(o)), o)
}

func (host) DataSet(name string, b []byte) error {
	if hostDataSet(sptr(name), sn(name), ptr(b), n32(b)) < 0 {
		return errors.New("its file was not kept (her log says why)")
	}
	return nil
}

func (host) Tell(action string, arg []byte) error {
	_, err := res(hostTell(sptr(action), sn(action), ptr(arg), n32(arg), ptr(why[:]), n32(why[:])))
	runtime.KeepAlive(arg)
	return err
}

func (host) ChatIn(msg, o []byte) (int, error) {
	return result(hostChatIn(ptr(msg), n32(msg), ptr(o), n32(o)), o)
}

func (host) QR(text string, o []byte) (int, error) {
	return result(hostQR(sptr(text), sn(text), ptr(o), n32(o)), o)
}

func (host) HTTPStart(req []byte) (uint32, error) {
	id, err := res(hostHTTPStart(ptr(req), n32(req), ptr(why[:]), n32(why[:])))
	return uint32(id), err
}

func (host) HTTPCancel(id uint32) { hostHTTPCancel(id) }

func (host) Random(b []byte) { hostRandom(ptr(b), n32(b)) }

func (host) MD5(in []byte, o *[16]byte) { hostMD5(ptr(in), n32(in), ptr(o[:])) }

func (host) SHA256(in []byte, o *[32]byte) { hostSHA256(ptr(in), n32(in), ptr(o[:])) }

func (host) HMAC(key, in []byte, o *[32]byte) {
	hostHMAC(ptr(key), n32(key), ptr(in), n32(in), ptr(o[:]))
}

func (host) HKDF(salt, ikm, info, o []byte) error {
	_, err := result(hostHKDF(ptr(salt), n32(salt), ptr(ikm), n32(ikm), ptr(info), n32(info), ptr(o), n32(o)), o)
	return err
}

func (host) PBKDF2(pass, salt []byte, iter int, o []byte) error {
	_, err := result(hostPBKDF2(ptr(pass), n32(pass), ptr(salt), n32(salt), uint32(iter), ptr(o), n32(o)), o)
	return err
}

func (host) SealAD(key, nonce, plain, ad, o []byte) (int, error) {
	return result(hostSealAD(ptr(key), n32(key), ptr(nonce), n32(nonce), ptr(plain), n32(plain), ptr(ad), n32(ad), ptr(o), n32(o)), o)
}

func (host) CTR(key, iv, in, o []byte) error {
	_, err := result(hostCTR(ptr(key), n32(key), ptr(iv), n32(iv), ptr(in), n32(in), ptr(o), n32(o)), o)
	return err
}

func (host) KeyNew(name string, pub *[32]byte) error {
	_, err := result(hostKeyNew(sptr(name), sn(name), ptr(pub[:]), 32), pub[:])
	return err
}

func (host) KeyPublic(name string, pub *[32]byte) error {
	_, err := result(hostKeyPublic(sptr(name), sn(name), ptr(pub[:]), 32), pub[:])
	return err
}

func (host) KeyDel(name string) error {
	if hostKeyDel(sptr(name), sn(name)) < 0 {
		return errors.New("refused (her log says why)")
	}
	return nil
}

func (host) X25519(name string, peer []byte, o *[32]byte) error {
	_, err := result(hostX25519(sptr(name), sn(name), ptr(peer), n32(peer), ptr(o[:]), 32), o[:])
	return err
}

func (host) Sign(name string, msg []byte, sig *[64]byte) error {
	_, err := result(hostSign(sptr(name), sn(name), ptr(msg), n32(msg), ptr(sig[:]), 64), sig[:])
	return err
}

func (host) Verify(pub, msg, sig []byte) bool {
	return hostVerify(ptr(pub), n32(pub), ptr(msg), n32(msg), ptr(sig), n32(sig)) == 1
}

func (host) KVGet(key string, o []byte) (int, error) {
	return result(hostKVGet(sptr(key), sn(key), ptr(o), n32(o)), o)
}

func (host) KVSet(key string, val []byte) error {
	if hostKVSet(sptr(key), sn(key), ptr(val), n32(val)) < 0 {
		return errors.New("not kept (her log says why)")
	}
	return nil
}

func (host) KVDel(key string) error {
	hostKVDel(sptr(key), sn(key))
	return nil
}

func (host) KVScan(prefix, from string, flags uint32, o []byte) (int, error) {
	return result(hostKVScan(sptr(prefix), sn(prefix), sptr(from), sn(from), flags, ptr(o), n32(o)), o)
}

func (host) SockOpen(spec []byte) (uint32, error) {
	id, err := res(hostSockOpen(ptr(spec), n32(spec), ptr(why[:]), n32(why[:])))
	return uint32(id), err
}

func (host) SockSend(id uint32, b []byte) error {
	switch hostSockSend(id, ptr(b), n32(b)) {
	case -1:
		return errors.New("closed")
	case -2:
		return errors.New("refused (her log says why)")
	}
	return nil
}

func (host) SockClose(id uint32) { hostSockClose(id) }

func (host) NoiseHello(id uint32, hello, o []byte) (int, error) {
	return result(hostNoiseHello(id, ptr(hello), n32(hello), ptr(o), n32(o)), o)
}

func (host) NoiseFinish(id uint32, payload, o []byte) (int, error) {
	return result(hostNoiseFinish(id, ptr(payload), n32(payload), ptr(o), n32(o)), o)
}

func (host) ProtoSchema(fdset []byte) error {
	_, err := res(hostProtoSchema(ptr(fdset), n32(fdset), ptr(why[:]), n32(why[:])))
	return err
}

func (host) ProtoDecode(typ string, b, o []byte) (int, error) {
	return result(hostProtoDecode(sptr(typ), sn(typ), ptr(b), n32(b), ptr(o), n32(o)), o)
}

func (host) ProtoEncode(typ string, doc, o []byte) (int, error) {
	return result(hostProtoEncode(sptr(typ), sn(typ), ptr(doc), n32(doc), ptr(o), n32(o)), o)
}

func (host) SignalIdentity(o *[36]byte) error {
	_, err := result(hostSigIdentity(ptr(o[:]), 36), o[:])
	return err
}

func (host) SignalPrekeys(count int, o []byte) (int, error) {
	return result(hostSigPrekeys(uint32(count), ptr(o), n32(o)), o)
}

func (host) SignalBundle(addr string, bundle []byte) error {
	_, err := res(hostSigBundle(sptr(addr), sn(addr), ptr(bundle), n32(bundle), ptr(why[:]), n32(why[:])))
	return err
}

func (host) SignalEncrypt(addr string, plain, o []byte) (int, int, error) {
	r := hostSigEncrypt(sptr(addr), sn(addr), ptr(plain), n32(plain), ptr(o), n32(o))
	if r < 0 {
		_, err := result(int32(r), o)
		return 0, 0, err
	}
	return int(r >> 32), int(uint32(r)), nil
}

func (host) SignalDecrypt(addr string, typ int, sealed, o []byte) (int, error) {
	return result(hostSigDecrypt(sptr(addr), sn(addr), uint32(typ), ptr(sealed), n32(sealed), ptr(o), n32(o)), o)
}

func (host) SignalGroupKey(group, sender string, o []byte) (int, error) {
	return result(hostSigGroupKey(sptr(group), sn(group), sptr(sender), sn(sender), ptr(o), n32(o)), o)
}

func (host) SignalGroupProcess(group, sender string, skdm []byte) error {
	_, err := res(hostSigGroupProcess(sptr(group), sn(group), sptr(sender), sn(sender), ptr(skdm), n32(skdm), ptr(why[:]), n32(why[:])))
	return err
}

func (host) SignalGroupEncrypt(group, sender string, plain, o []byte) (int, error) {
	return result(hostSigGroupEncrypt(sptr(group), sn(group), sptr(sender), sn(sender), ptr(plain), n32(plain), ptr(o), n32(o)), o)
}

func (host) SignalGroupDecrypt(group, sender string, sealed, o []byte) (int, error) {
	return result(hostSigGroupDecrypt(sptr(group), sn(group), sptr(sender), sn(sender), ptr(sealed), n32(sealed), ptr(o), n32(o)), o)
}

func (host) SignalForget(addr string) error {
	_, err := res(hostSigForget(sptr(addr), sn(addr), ptr(why[:]), n32(why[:])))
	return err
}

func (host) SignalImport() (int, error) { return res(hostSigImport(ptr(why[:]), n32(why[:]))) }

func (host) SignalReset() error {
	_, err := res(hostSigReset(ptr(why[:]), n32(why[:])))
	return err
}
