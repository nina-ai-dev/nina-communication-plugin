// Package export takes the old process plugin's WhatsApp device (its whatsmeow SQLite store) to the module: Nina's
// Signal store and held keys take its records from wire-import.jsonl (signal_import: they never pass through the
// module), the module its account from whatsapp-import.json. Both are written mode 600 into the plugin's data
// folder; Nina removes wire-import.jsonl once taken, the module empties whatsapp-import.json.
//
// Run once, with the old plugin stopped (cmd/nina-whatsapp-export). It reads whatsmeow's tables as they are
// (go.mau.fi/whatsmeow store/sqlstore, MPL-2.0; NOTICE) and never prints key material.
package export

import (
	"context"
	"crypto/ecdh"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.mau.fi/whatsmeow/proto/waAdv"
	"google.golang.org/protobuf/proto"
)

// Files it writes into the data folder.
const (
	WireFile    = "wire-import.jsonl"    // nina-live wire/signal/import.go's lines
	AccountFile = "whatsapp-import.json" // the module's (plugin.ImportFile)
)

// Summary is what was exported: counts and the device's number's last digits, never a key.
type Summary struct {
	Device                                                    string // its number's last four digits
	Prekeys, Sessions, Identities, SenderKeys, LIDs, Migrated int
}

func (s Summary) String() string {
	return fmt.Sprintf("the device of the number ending %s: %d prekeys, %d sessions (%d moved to LIDs), %d identities, %d sender keys, %d LID mappings",
		s.Device, s.Prekeys, s.Sessions, s.Migrated, s.Identities, s.SenderKeys, s.LIDs)
}

type line struct {
	Kind   string `json:"kind"`
	ID     uint32 `json:"id,omitempty"`
	Priv   []byte `json:"priv,omitempty"`
	Sig    []byte `json:"sig,omitempty"`
	Pub    []byte `json:"pub,omitempty"`
	Addr   string `json:"addr,omitempty"`
	Group  string `json:"group,omitempty"`
	Sender string `json:"sender,omitempty"`
	Name   string `json:"name,omitempty"`
	Record []byte `json:"record,omitempty"`
}

type mapping struct {
	PN  string `json:"pn"`
	LID string `json:"lid"`
}

type account struct {
	JID         string    `json:"jid"`
	LID         string    `json:"lid,omitempty"`
	IdentityPub []byte    `json:"identity_pub"`
	Account     []byte    `json:"account"`
	PushName    string    `json:"push_name,omitempty"`
	Platform    string    `json:"platform,omitempty"`
	Business    string    `json:"business,omitempty"`
	NCT         []byte    `json:"nct,omitempty"`
	LIDMap      []mapping `json:"lid_map"`
}

// Export writes a device of the store (jid "": its only one) into dir.
func Export(ctx context.Context, db *sql.DB, jid, dir string) (Summary, error) {
	var s Summary
	q := `SELECT jid, COALESCE(lid, ''), registration_id, noise_key, identity_key, signed_pre_key, signed_pre_key_id,
		signed_pre_key_sig, adv_details, adv_account_sig, adv_account_sig_key, adv_device_sig, platform, business_name,
		push_name FROM whatsmeow_device`
	var args []any
	if jid != "" {
		q += ` WHERE jid = ?`
		args = append(args, jid)
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return s, fmt.Errorf("its devices: %w", err)
	}
	type device struct {
		jid, lid                         string
		reg                              int64
		noise, ident, spk                []byte
		spkID                            int64
		spkSig, det, asig, askey, devsig []byte
		platform, business, push         string
	}
	var devs []device
	for rows.Next() {
		var d device
		if err := rows.Scan(&d.jid, &d.lid, &d.reg, &d.noise, &d.ident, &d.spk, &d.spkID, &d.spkSig, &d.det, &d.asig,
			&d.askey, &d.devsig, &d.platform, &d.business, &d.push); err != nil {
			rows.Close()
			return s, fmt.Errorf("its device: %w", err)
		}
		devs = append(devs, d)
	}
	rows.Close()
	switch {
	case len(devs) == 0:
		return s, errors.New("no linked device in the store")
	case len(devs) > 1:
		return s, fmt.Errorf("%d devices in the store: name one (-jid)", len(devs))
	}
	d := devs[0]
	if len(d.ident) != 32 || len(d.noise) != 32 || len(d.spk) != 32 || len(d.spkSig) != 64 {
		return s, errors.New("its device's keys are not whole")
	}
	user, _, _ := strings.Cut(d.jid, "@")
	user, _, _ = strings.Cut(user, ":")
	if len(user) > 4 {
		s.Device = user[len(user)-4:]
	}

	priv, err := ecdh.X25519().NewPrivateKey(d.ident)
	if err != nil {
		return s, errors.New("its identity key")
	}
	acc, err := proto.Marshal(&waAdv.ADVSignedDeviceIdentity{Details: d.det, AccountSignature: d.asig,
		AccountSignatureKey: d.askey, DeviceSignature: d.devsig})
	if err != nil {
		return s, err
	}
	a := account{JID: d.jid, LID: d.lid, IdentityPub: priv.PublicKey().Bytes(), Account: acc, PushName: d.push,
		Platform: d.platform, Business: d.business, LIDMap: []mapping{}}

	var out []line
	out = append(out, line{Kind: "identity-key", Priv: d.ident}, line{Kind: "registration-id", ID: uint32(d.reg)},
		line{Kind: "signed-prekey", ID: uint32(d.spkID), Priv: d.spk, Sig: d.spkSig},
		line{Kind: "key", Name: "noise", Priv: d.noise})

	// prekeys: every one still kept (uploaded or not: a peer may still use those on the server)
	err = each(ctx, db, `SELECT key_id, key FROM whatsmeow_pre_keys WHERE jid = ?`, []any{d.jid}, func(r *sql.Rows) error {
		var id int64
		var k []byte
		if err := r.Scan(&id, &k); err != nil {
			return err
		}
		out = append(out, line{Kind: "prekey", ID: uint32(id), Priv: k})
		s.Prekeys++
		return nil
	})
	if err != nil {
		return s, fmt.Errorf("its prekeys: %w", err)
	}

	// numbers' LIDs (whatsmeow keeps users only)
	lidOf := map[string]string{}
	err = each(ctx, db, `SELECT lid, pn FROM whatsmeow_lid_map`, nil, func(r *sql.Rows) error {
		var lid, pn string
		if err := r.Scan(&lid, &pn); err != nil {
			return err
		}
		lidOf[pn] = lid
		a.LIDMap = append(a.LIDMap, mapping{PN: pn + "@s.whatsapp.net", LID: lid + "@lid"})
		s.LIDs++
		return nil
	})
	if err != nil {
		return s, fmt.Errorf("its LID map: %w", err)
	}
	// sessions and identities: a number's moved to its LID (as whatsmeow's migrateSessionStore) unless there is one
	sessions, identities := map[string][]byte{}, map[string][]byte{}
	var sessOrder, idOrder []string
	err = each(ctx, db, `SELECT their_id, session FROM whatsmeow_sessions WHERE our_jid = ?`, []any{d.jid}, func(r *sql.Rows) error {
		var addr string
		var rec []byte
		if err := r.Scan(&addr, &rec); err != nil {
			return err
		}
		if len(rec) > 0 {
			sessions[addr] = rec
			sessOrder = append(sessOrder, addr)
		}
		return nil
	})
	if err != nil {
		return s, fmt.Errorf("its sessions: %w", err)
	}
	err = each(ctx, db, `SELECT their_id, identity FROM whatsmeow_identity_keys WHERE our_jid = ?`, []any{d.jid}, func(r *sql.Rows) error {
		var addr string
		var pub []byte
		if err := r.Scan(&addr, &pub); err != nil {
			return err
		}
		identities[addr] = pub
		idOrder = append(idOrder, addr)
		return nil
	})
	if err != nil {
		return s, fmt.Errorf("its identities: %w", err)
	}
	moved := func(addr string, have map[string][]byte) string {
		name, dev, ok := strings.Cut(addr, ":")
		if !ok || strings.Contains(name, "_") {
			return addr
		}
		lid := lidOf[name]
		if lid == "" {
			return addr
		}
		to := lid + "_1:" + dev
		if _, there := have[to]; there {
			return addr
		}
		return to
	}
	for _, addr := range sessOrder {
		to := moved(addr, sessions)
		if to != addr {
			s.Migrated++
		}
		out = append(out, line{Kind: "session", Addr: to, Record: sessions[addr]})
		s.Sessions++
	}
	for _, addr := range idOrder {
		out = append(out, line{Kind: "identity", Addr: moved(addr, identities), Pub: identities[addr]})
		s.Identities++
	}
	err = each(ctx, db, `SELECT chat_id, sender_id, sender_key FROM whatsmeow_sender_keys WHERE our_jid = ?`, []any{d.jid}, func(r *sql.Rows) error {
		var chat, sender string
		var rec []byte
		if err := r.Scan(&chat, &sender, &rec); err != nil {
			return err
		}
		out = append(out, line{Kind: "sender-key", Group: chat, Sender: sender, Record: rec})
		s.SenderKeys++
		return nil
	})
	if err != nil {
		return s, fmt.Errorf("its sender keys: %w", err)
	}
	// its NCT salt (cstoken), when the store has the table and one
	db.QueryRowContext(ctx, `SELECT salt FROM whatsmeow_nct_salt WHERE our_jid = ?`, d.jid).Scan(&a.NCT)

	var w strings.Builder
	enc := json.NewEncoder(&w)
	for _, l := range out {
		if err := enc.Encode(l); err != nil {
			return s, err
		}
	}
	accJSON, err := json.Marshal(a)
	if err != nil {
		return s, err
	}
	if err := write(filepath.Join(dir, WireFile), []byte(w.String())); err != nil {
		return s, err
	}
	if err := write(filepath.Join(dir, AccountFile), accJSON); err != nil {
		return s, err
	}
	return s, nil
}

func each(ctx context.Context, db *sql.DB, q string, args []any, f func(*sql.Rows) error) error {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := f(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// write writes a file mode 600, atomically.
func write(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
