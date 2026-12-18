// nina-communication-card: the WhatsApp plugin's card on her Settings (cards.json, settings: true), the one WhatsApp
// card on every Nina, a desktop's and a phone's (the maintainer, 2026-12-09: "plugins should be the same on host and on
// the Android, so the cards should be the same"; her own built-in WhatsApp card, nina-cards.js nina-whatsapp-card, is
// retired). Its WhatsApp: the state, the linked number (masked), "Link by code" (the phone number in, an 8-character
// code out, with the steps on the phone), "Show QR instead", Unlink; the groups it is in, ticked for her screen (her
// WhatsApp card there), with a filter, Save and "Read her groups again". Whom she answers is not chosen here (the
// maintainer, 2026-12-09): the ticked groups are hers, and her answering switch is on her home card (nina-chat-card).
// It talks to the module through her panel (plugin_call to its /ui/…, which answers only whether it failed: its state
// and groups come back as plugin events "whatsapp_state" and "whatsapp_groups"), and to her settings by her action
// whatsapp_show: the groups on her screen are her settings' (kept with them, given to the plugin at each start).
await customElements.whenDefined("nina-chat-card"); // nina-cards.js loaded: window.Nina is there
const { Base, api, stream } = window.Nina;
const PLUGIN = "communication", CHANNEL = "whatsapp";
const call = (path, body) => api("/api/do", { action: "plugin_call", arg: JSON.stringify({ plugin: PLUGIN, path, body: body || {} }) });
const esc = (s) => String(s ?? "").replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
const when = (s) => s ? new Date(s * 1000).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit", hourCycle: "h23" }) : "";
const SAYS = { unlinked: "not linked", linking: "linking…", connecting: "connecting…", connected: "connected", waiting: "waiting to connect again", logged_out: "logged out by the phone" };

// a group's name as her settings name it: the plugin matches them without case or surrounding spaces
const same = (a, b) => String(a).trim().toLowerCase() === String(b).trim().toLowerCase();
// groupRows: the groups listed: those it is in (sorted by the plugin), then those her settings show that it is not in
// now (to be unticked); each ticked when shown; only those with the filter in their name
function groupRows(groups, chosen, filter) {
  const all = [...(groups || [])], f = String(filter || "").trim().toLowerCase();
  for (const c of chosen || []) if (String(c).trim() && !all.some((g) => same(g, c))) all.push(c);
  return all.filter((name) => !f || name.toLowerCase().includes(f))
    .map((name) => ({ name, on: (chosen || []).some((c) => same(c, name)), gone: !(groups || []).some((g) => same(g, name)) }));
}
// toggled: the groups shown with one ticked or not
function toggled(chosen, name, on) {
  const rest = (chosen || []).filter((c) => !same(c, name));
  return on ? [...rest, name] : rest;
}

class NinaCommunicationCard extends Base {
  get css() {
    return `
      .row input.phone { flex: 1; } .msg { min-height: 1.2em; } .err { color: #f0a08a; }
      .code { font: 600 2.4em/1.2 ui-monospace, monospace; letter-spacing: .12em; text-align: center; margin: 8px 0; }
      .qr { display: block; margin: 8px auto; width: 240px; height: 240px; background: #fff; border-radius: 8px; padding: 8px; }
      ol { margin: 4px 0 4px 1.2em; padding: 0; } h4 { margin: 10px 0 2px; font-weight: 600; font-size: .95em; } [hidden] { display: none !important; }
      .groups { --list-height: 220px; } .groups .item { align-items: center; cursor: pointer; padding: 5px 0; }
`; // its groups' checkboxes: her sheet's switch (acasa nina-ui.js)
  }
  setConfig(c) {
    this.c = c || {};
    if (this.root) return;
    const el = this.frame("weather", 2, "mdi:whatsapp", "WhatsApp", "her chat on a WhatsApp number: a linked device of it");
    el.innerHTML = `
      <div class="unlinked">
        <div class="note">Nina becomes a linked device of a WhatsApp number (best a number of her own). Give the number
          with its country code: a code appears here, which you type on that number's phone.</div>
        <div class="row"><label>Number</label><input class="phone" type="tel" autocomplete="off" placeholder="+49 151 …"><button class="bycode">Link by code</button></div>
        <div class="row"><button class="ghost byqr">Show QR instead</button></div>
      </div>
      <div class="linking" hidden>
        <div class="viacode" hidden>
          <div class="code"></div>
          <ol class="note"><li>On the phone: WhatsApp → <b>Linked devices</b> → <b>Link a device</b></li>
            <li><b>Link with phone number instead</b></li><li>type the code above</li></ol>
        </div>
        <div class="viaqr" hidden><img class="qr" alt="QR code"><div class="note">On the phone: WhatsApp → <b>Linked devices</b> → <b>Link a device</b>, and scan it.</div></div>
        <div class="row"><span class="note left"></span><button class="ghost cancel">Cancel</button></div>
      </div>
      <div class="linked" hidden>
        <div class="row"><label>Number</label><span class="number"></span></div>
        <div class="row"><button class="ghost connect" hidden>Connect</button><button class="ghost unlink">Unlink</button><span class="note">removes this device from the number and forgets its keys</span></div>
        <div class="row"><label>Your own number</label><input class="ownnum" type="tel" autocomplete="off" placeholder="+49 151 …"><button class="ghost ownsave">Save</button></div>
        <div class="note ownnote">Only what you write her yourself, directly from this number, is yours: what she does for you there goes at once. Everyone else, and every group, is asked first. Empty: no one's.</div>
      </div>
      <div class="note msg sm"></div>
      <div class="gsec" hidden>
        <h4>Groups on her screen</h4>
        <div class="row"><label>Find</label><input class="filter" placeholder="a group's name"></div>
        <div class="list groups"></div>
        <div class="row"><button class="save">Save</button><button class="ghost refresh">Read her groups again</button><span class="note gmsg"></span></div>
        <div class="note">Ticked groups are hers: on her home card, and she answers there what names her. Whether she answers at all is her home card's switch.</div>
      </div>`;
    const q = (x) => this.root.querySelector(x);
    q(".bycode").addEventListener("click", () => this.act("asking WhatsApp for a code…", () => call("/ui/link-code", { phone: q(".phone").value })));
    q(".byqr").addEventListener("click", () => this.act("connecting…", () => call("/ui/link-qr")));
    q(".cancel").addEventListener("click", () => this.act("", () => call("/ui/cancel")));
    q(".connect").addEventListener("click", () => this.act("connecting…", () => call("/ui/connect")));
    q(".ownsave").addEventListener("click", () => this.act("saving your number…", () => call("/ui/owner", { phone: q(".ownnum").value })).then(() => { q(".ownnum").value = ""; }));
    q(".unlink").addEventListener("click", () => {
      if (confirm("Unlink WhatsApp? This device is removed from the number; linking again makes a new one.")) this.act("unlinking…", () => call("/ui/unlink"));
    });
    if (this.c.expanded) q(".groups").style.setProperty("--list-height", this.c.list_height || "50vh");
    q(".filter").addEventListener("input", () => this.groups());
    q(".save").addEventListener("click", () => this.save(this.chosen || []));
    q(".refresh").addEventListener("click", () => {
      this.reading = true; this.gsay("reading…");
      call("/ui/groups-refresh").then((r) => { if (r && r.error) { this.reading = false; this.gsay(r.error, true); } });
    });
  }
  getCardSize() { return 5; }
  async act(wait, f) {
    const where = this.root.querySelector(".sm");
    where.classList.remove("err"); where.textContent = wait;
    const r = await f().catch((e) => ({ error: String(e) }));
    if (r && r.error) { where.classList.add("err"); where.textContent = r.error; return; }
    where.textContent = "";
    if (r && r.state) this.wa(r);
  }
  connectedCallback() {
    if (this.listening) return;
    this.listening = true;
    stream().addEventListener("ev", (m) => {
      const e = JSON.parse(m.data);
      if (e.ev === "settings") return this.shownBy(e.whatsapp_show, false);
      if (e.ev !== "plugin" || e.plugin !== PLUGIN) return;
      if (e.event === "whatsapp_state") this.wa(e.data || e);
      if (e.event === "whatsapp_groups") this.took(e);
    });
    // every state comes as an event (whatsapp_state, whatsapp_groups): a plugin_call's answer is her own state, not the
    // module's; it is drawn only if it carries a state
    call("/ui/state").then((r) => { if (r && r.error) this.root.querySelector(".sub").textContent = "the WhatsApp plugin is not running: " + r.error; else if (r && r.state) this.wa(r); });
    call("/ui/groups");
    api("/api/state").then((s) => this.shownBy(s.facts?.settings?.whatsapp_show, false)).catch(() => {});
  }
  // took: the plugin's groups and those it shows (null: her settings have not said: theirs, if they told)
  took(g) {
    this.list = g.groups || [];
    if (g.show) this.shownBy(g.show, true);
    else this.groups();
    if (g.error) { this.reading = false; this.gsay(g.error, true); }
    else if (this.reading) { this.reading = false; this.gsay("read", false, 3000); }
  }
  // shownBy: the groups shown, as the plugin or her settings say (the plugin's first: it is what her screen shows);
  // while the person ticks (unsaved), their ticks stay
  shownBy(show, plugin) {
    if (!Array.isArray(show) || (!plugin && this.fromPlugin)) return;
    if (plugin) this.fromPlugin = true;
    this.saved = show.slice();
    if (!this.dirty) this.chosen = show.slice();
    this.groups();
  }
  gsay(t, err, clear) {
    const m = this.root.querySelector(".gmsg");
    m.textContent = t; m.classList.toggle("err", !!err);
    if (clear) setTimeout(() => { if (m.textContent === t) m.textContent = ""; }, clear);
  }
  // save: the groups on her screen into her settings (whatsapp_show), which give them to the plugin
  async save(names) {
    this.gsay("saving…");
    const r = await api("/api/do", { action: "whatsapp_show", arg: names.join(", ") }).catch((e) => ({ error: String(e) }));
    if (r && r.error) return this.gsay("not saved: " + r.error, true);
    this.saved = names.slice(); this.dirty = false; this.chosen = names.slice();
    this.gsay("saved", false, 3000);
    this.groups();
  }
  groups() {
    const box = this.root.querySelector(".groups"), rows = groupRows(this.list, this.chosen, this.root.querySelector(".filter").value);
    box.replaceChildren();
    if (!rows.length) {
      box.innerHTML = `<div class="empty">${(this.list || []).length || (this.chosen || []).length ? "no group by that name" : "in no group yet: add her number to one, then read her groups again"}</div>`;
      return;
    }
    for (const g of rows) {
      const lab = document.createElement("label"); lab.className = "item";
      lab.innerHTML = `<input type="checkbox"${g.on ? " checked" : ""}><span class="what">${esc(g.name)}${g.gone ? ` <span class="pill">not among its groups now</span>` : ""}</span>`;
      lab.querySelector("input").addEventListener("change", (ev) => { this.dirty = true; this.chosen = toggled(this.chosen, g.name, ev.target.checked); });
      box.append(lab);
    }
  }
  wa(st) {
    const q = (x) => this.root.querySelector(x);
    const linking = !!st.linking;
    q(".unlinked").hidden = st.linked || linking; q(".linking").hidden = !linking; q(".linked").hidden = !st.linked;
    q(".sub").textContent = (SAYS[st.state] || st.state || "") + (st.error ? ": " + st.error : "") + (st.migrated ? " (the old plugin's device)" : "");
    q(".viacode").hidden = st.linking !== "code"; q(".viaqr").hidden = st.linking !== "qr";
    q(".code").textContent = st.code || "…";
    if (st.qr) q(".qr").src = st.qr;
    q(".left").textContent = linking && st.left ? `${st.left} s left` : "";
    q(".number").textContent = st.number ? `${st.number}${st.name ? " (" + st.name + ")" : ""}` : "";
    q(".connect").hidden = !(st.linked && st.state === "waiting" && !st.connected);
    q(".gsec").hidden = !st.linked;
    q(".ownnum").placeholder = st.owner ? `yours: ${st.owner} (empty and Save: no one's)` : "+49 151 … (none yet: no one's)";
  }

}
customElements.define("nina-communication-card", NinaCommunicationCard);
