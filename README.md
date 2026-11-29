# nina-communication-plugin

Nina's communication plugin: her own chat on the person's WhatsApp number, as a linked device. Messages to and
from her, and the groups she reads. Install it from her Settings (Plugins, from the official marketplace
`nina-ai-dev/nina-plugins`); until it is installed she has no WhatsApp.

- `binding/`: the Go part (package `binding`, registers `communication`), linked by the deployment's binary.
  It wires nina-live's `whatsapp` package: her channel, the link step of her guided setup, her WhatsApp goals.
- `plugin.yaml`: the manifest (setup step, settings fields for her Plugins card, the web part).
- `web/cards.json`: her Settings' WhatsApp card (`nina-whatsapp-card`, from her own UI).

The link (her WhatsApp store) stays in the deployment's own files (`~/.local/share/nina/whatsapp.db`); uninstalling
the plugin never deletes it, so installing it again finds her still linked.

## Writing a plugin's cards

A plugin's `web/` cards run on her screens, and inside Home Assistant's dashboards they are handed Home Assistant's
`hass` object. A card must talk to Nina only through her panel (`POST /api/do` with an action, `GET /api/state`,
the `/api/events` stream) and never call Home Assistant services or anything else directly: physical actuation stays
accountable through her rules. The marketplace's certification checks it.
