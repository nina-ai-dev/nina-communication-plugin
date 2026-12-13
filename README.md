# nina-communication-plugin

Nina's WhatsApp channel: her own chat on a WhatsApp number, as a linked device of it. People write to her (directly,
or naming her in a group) and she answers, in the chats you approve. Install it from her Settings (Plugins, from the
official marketplace `nina-ai-dev/nina-plugins`); until it is installed she has no WhatsApp.

Since 0.3.0 it is a small WASM module (`nina-communication.wasm`) loaded into Nina's own process, on her plugin
contract (nina-live `wasmplug/ABI.md`), the same file on a desktop, a Pi and Nina Pocket (Android). It carries only
WhatsApp's protocol, rewritten from [whatsmeow](https://github.com/tulir/whatsmeow) (MPL-2.0, see NOTICE) as a state
machine; Nina does the rest:

| Nina (nina-live) | the module (this repo) |
|---|---|
| the websocket, its Noise channel and WhatsApp's binary codec (`sock_*`, `noise_*`) | the handshake's messages, the server's certificate chain checked against WhatsApp's root key |
| the Signal protocol and its store: identity, prekeys, sessions, sender keys (`signal_*`) | which device to seal for, bundles fetched, prekeys uploaded and topped up, retries |
| held keys (its Noise key, a link's ephemeral key), X25519, XEdDSA, HKDF, PBKDF2, AES | linking by code and by QR, the account's signature checked, its device identity signed |
| protobuf from schemas (`proto_*`), its own small store (`kv_*`) | the pruned WhatsApp schemas (`plugin/schema.go`), numbers' LIDs |
| her channel layer (`chat/`): whom she answers, throttling, the messages kept, `chat_read`, her screens | a message decrypted and told (`chat_in`), her answer sent (`/chat/send`), typing (`/chat/typing`), a chosen group's members for her book (`/chat/members`), a group she makes with people of it (`/chat/group-create`, `/chat/group`) |

No private key ever enters the module: its keys are Nina's, held by name.

- `cmd/nina-communication`: the module's edge (her facilities as imports, its exports); `plugin/`: the protocol.
- `cmd/nina-whatsapp-export`, `export/`: takes a 0.2.x process plugin's device over (below).
- `web/`: its Settings card (`nina-communication-card`), her one WhatsApp card on every Nina (a desktop's and a
  phone's): the state, the linked number (masked), Link by code, Show QR instead, Unlink, the groups it is in ticked
  for her screen (her settings keep them: `whatsapp_show`), and her side of the channel (whom she answers, the chats
  she has seen, approved or not), which is Nina's (`chat_state`, `chat_set`). `test/`: its card's tests
  (`node --test test/*.test.mjs`).
- `moduletest/`, `internal/fakewa`: the module as Nina loads it, against a fake WhatsApp server made of whatsmeow's
  own pieces and people with whatsmeow's Signal stores. No real server, no real number.

## Linking

Best a number of her own (a spare SIM, a second number): she is then a person in your chats. On her Settings, the
WhatsApp card:

- **Link by code**: type the number with its country code (`+49 151 …`) and press Link by code. An 8-character code
  appears (`ABCD-EFGH`). On that number's phone: WhatsApp → **Linked devices** → **Link a device** → **Link with
  phone number instead**, and type the code. The code lasts while the card counts down (about 2½ minutes).
- **Show QR instead**: scan it on the phone under Linked devices → Link a device.

Then approve the chats she may answer on the same card (a chat appears there, waiting, when someone first writes).
The groups it is in are listed there too: tick those for her WhatsApp card on her screen and **Save** (her settings
keep them); **Read her groups again** after she is added to a new group.
**Unlink** removes her device from the number and forgets everything of it: its keys, its Signal store, its
account. Linking again makes a new device.

On a person's own (primary) number she keeps only the number's own chat ("Message yourself") unless told otherwise:
the plugin's `keep` setting (below).

## Moving from 0.2.x (the process plugin)

0.2.x kept its device in whatsmeow's store, `whatsapp.db` in the plugin's data folder (`plugins-data/communication`
beside her log, or the `store` its config named). Two ways:

1. **Take the device over** (no relinking; the phone sees the same linked device). With the old plugin stopped
   (Nina stopped):

   ```
   nina-whatsapp-export -store ~/.local/share/nina/plugins-data/communication/whatsapp.db
   ```

   (`go run ./cmd/nina-whatsapp-export …` from this repo, or the release's `nina-whatsapp-export-<os>-<arch>`). It
   writes `wire-import.jsonl` (the Signal records and the Noise key, for Nina's `signal_import`) and
   `whatsapp-import.json` (the account: its number, LID, signed device identity, LIDs known) beside the store, mode
   600, and prints counts only. Install 0.3.0 and start Nina: at its first start the module has Nina take the records
   (she removes the file), checks that her identity is now the old one, and logs in as the old device. Once it shows
   connected, delete `whatsapp.db`: it still holds the device's keys.
2. **Link again**: install 0.3.0, Unlink the old device on the phone (Linked devices), and link by code or QR.

Either way the old plugin's settings (`answer`, `keep`, `names`, `show`, `min_gap`, `per_hour`, from its config) are
carried onto Nina's channel settings once, at the first connection: `self` approves only the number's own chat and
tells her no other, `none` answers no one, `named` answers who names her.

Never run the old plugin and the module on the same device at once: WhatsApp keeps one connection per device and
closes the other ("replaced"; the module then waits for Connect on its card).

## What Nina keeps

In the plugin's data folder (mode 600): Nina's store for it (its Signal records, its held keys, its own small store
of numbers' LIDs) and its settings (`config`: the device's number and LID, its signed device identity, its push name,
the WhatsApp Web version). The messages are her channel layer's (`chat.db`), kept as her channel settings say. The
history WhatsApp offers a new device is acknowledged and not read: she keeps what comes from the link on.

## Building

```
go test ./...                                                   # the module built for wasip1 and run as Nina loads it
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o nina-communication.wasm ./cmd/nina-communication
tinygo build -target=wasip1 -buildmode=c-shared -no-debug -opt=z -o nina-communication.wasm ./cmd/nina-communication
go run ./internal/schemagen > plugin/schema.go                  # its WhatsApp schemas, after a whatsmeow update
```

The module imports no framework (no fmt, reflect, os, encoding/json; CI checks it). A tag `v*` releases the TinyGo
module and the exporters.

## Writing a plugin's cards

A plugin's `web/` cards run on her screens, and inside Home Assistant's dashboards they are handed Home Assistant's
`hass` object. A card must talk to Nina only through her panel (`POST /api/do` with an action, `GET /api/state`,
the `/api/events` stream) and never call Home Assistant services or anything else directly: physical actuation stays
accountable through her rules. The marketplace's certification checks it.
