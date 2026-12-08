// nina-communication-card: the WhatsApp plugin's card on her Settings (cards.json, settings: true). Its WhatsApp: the
// state, the linked number (masked), "Link by code" (the phone number in, an 8-character code out, with the steps on
// the phone), "Show QR instead", Unlink; then her side of the channel, which is Nina's (nina-live chat/,
// docs/design/channels.md): whom she answers and the chats she has seen there, each approved or not, on her screen or
// not. It talks to the module through her panel (plugin_call to its /ui/…; its state back as plugin events
// "whatsapp_state") and to her channel layer by her actions chat_state and chat_set (the plugin's "chat_state" events).
await customElements.whenDefined("nina-whatsapp-card"); // nina-cards.js loaded: window.Nina is there
const { Base, api, stream } = window.Nina;
const PLUGIN = "communication", CHANNEL = "whatsapp";
const call = (path, body) => api("/api/do", { action: "plugin_call", arg: JSON.stringify({ plugin: PLUGIN, path, body: body || {} }) });
const chatDo = (action, body) => api("/api/do", { action, arg: JSON.stringify({ channel: CHANNEL, ...(body || {}) }) });
const esc = (s) => String(s ?? "").replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
const when = (s) => s ? new Date(s * 1000).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit", hourCycle: "h23" }) : "";
const SAYS = { unlinked: "not linked", linking: "linking…", connecting: "connecting…", connected: "connected", waiting: "waiting to connect again", logged_out: "logged out by the phone" };

class NinaCommunicationCard extends Base {
  get css() {
    return `
      .chats { display: flex; flex-direction: column; gap: 4px; margin: 6px 0; max-height: 40vh; overflow-y: auto; }
      .c { display: flex; align-items: center; gap: 10px; background: rgba(0,0,0,.35); border-radius: 10px; padding: 6px 12px; }
      .c .n { flex: 1; min-width: 0; } .c .n small { display: block; opacity: .7; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
      .c.waiting { background: rgba(160,110,20,.45); } .c label { white-space: nowrap; font-size: .85em; }
      .row input.phone { flex: 1; } .msg { min-height: 1.2em; } .err { color: #f0a08a; }
      .code { font: 600 2.4em/1.2 ui-monospace, monospace; letter-spacing: .12em; text-align: center; margin: 8px 0; }
      .qr { display: block; margin: 8px auto; width: 240px; height: 240px; background: #fff; border-radius: 8px; padding: 8px; }
      ol { margin: 4px 0 4px 1.2em; padding: 0; } h4 { margin: 10px 0 2px; font-weight: 600; font-size: .95em; } [hidden] { display: none !important; }`;
  }
  setConfig(c) {
    this.c = c || {};
    if (this.root) return;
    const el = this.frame("weather", 2, "mdi:whatsapp", "WhatsApp", "her chat on a WhatsApp number: a linked device of it");
    el.innerHTML = `
      <div class="off">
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
      <div class="on" hidden>
        <div class="row"><label>Number</label><span class="number"></span></div>
        <div class="row"><button class="ghost connect" hidden>Connect</button><button class="ghost unlink">Unlink</button><span class="note">removes this device from the number and forgets its keys</span></div>
      </div>
      <div class="note msg sm"></div>
      <h4>Whom she answers</h4>
      <div class="row"><label>Answer</label><select class="answer">
        <option value="named">direct messages, and in groups when named or replied to</option>
        <option value="direct">direct messages only</option>
        <option value="none">nobody (she keeps and reads them)</option></select></div>
      <div class="row"><label>Any chat</label><input class="open" type="checkbox"><span class="note">answer every chat, not only those approved below</span></div>
      <h4>Chats</h4><div class="chats"></div>`;
    const q = (x) => this.root.querySelector(x);
    q(".bycode").addEventListener("click", () => this.act("asking WhatsApp for a code…", () => call("/ui/link-code", { phone: q(".phone").value })));
    q(".byqr").addEventListener("click", () => this.act("connecting…", () => call("/ui/link-qr")));
    q(".cancel").addEventListener("click", () => this.act("", () => call("/ui/cancel")));
    q(".connect").addEventListener("click", () => this.act("connecting…", () => call("/ui/connect")));
    q(".unlink").addEventListener("click", () => {
      if (confirm("Unlink WhatsApp? This device is removed from the number; linking again makes a new one.")) this.act("unlinking…", () => call("/ui/unlink"));
    });
    q(".answer").addEventListener("change", () => this.act("", () => chatDo("chat_set", { answer: q(".answer").value })));
    q(".open").addEventListener("change", () => this.act("", () => chatDo("chat_set", { open: q(".open").checked })));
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
      if (e.ev !== "plugin" || e.plugin !== PLUGIN) return;
      if (e.event === "whatsapp_state") this.wa(e.data || e);
      if (e.event === "chat_state") this.chats(e);
    });
    call("/ui/state").then((r) => { if (r && r.error) this.root.querySelector(".sub").textContent = "the WhatsApp plugin is not running: " + r.error; else if (r && r.state) this.wa(r); }); // its state comes as the event whatsapp_state
    chatDo("chat_state");
  }
  wa(st) {
    const q = (x) => this.root.querySelector(x);
    const linking = !!st.linking;
    q(".off").hidden = st.linked || linking; q(".linking").hidden = !linking; q(".on").hidden = !st.linked;
    q(".sub").textContent = (SAYS[st.state] || st.state || "") + (st.error ? ": " + st.error : "") + (st.migrated ? " (the old plugin's device)" : "");
    q(".viacode").hidden = st.linking !== "code"; q(".viaqr").hidden = st.linking !== "qr";
    q(".code").textContent = st.code || "…";
    if (st.qr) q(".qr").src = st.qr;
    q(".left").textContent = linking && st.left ? `${st.left} s left` : "";
    q(".number").textContent = st.number ? `${st.number}${st.name ? " (" + st.name + ")" : ""}` : "";
    q(".connect").hidden = !(st.linked && st.state === "waiting" && !st.connected);
  }
  chats(st) {
    const q = (x) => this.root.querySelector(x), set = st.settings || {};
    q(".answer").value = set.answer || "named"; q(".open").checked = !!set.open;
    const box = q(".chats"); box.replaceChildren();
    if (!(st.chats || []).length) { box.innerHTML = `<div class="note">no chat yet: write to the number, or add it to a group</div>`; return; }
    for (const c of st.chats) {
      const d = document.createElement("div");
      d.className = "c" + (c.approved ? "" : " waiting");
      d.innerHTML = `<div class="n">${esc(c.name || c.chat)} <small>${c.kind === "group" ? "group" : "direct"} · ${esc(when(c.last))} · ${esc(c.last_from)}: ${esc(c.last_text)}</small></div>
        <label><input type="checkbox" class="ap"${c.approved ? " checked" : ""}${set.open ? " disabled" : ""}> she answers</label>
        <label><input type="checkbox" class="sh"${c.shown ? " checked" : ""}> on her screen</label>`;
      d.querySelector(".ap").addEventListener("change", (ev) => this.act("", () => chatDo("chat_set", { approve: { [c.chat]: ev.target.checked } })));
      d.querySelector(".sh").addEventListener("change", (ev) => this.act("", () => chatDo("chat_set", { show: { [c.chat]: ev.target.checked } })));
      box.append(d);
    }
  }
}
customElements.define("nina-communication-card", NinaCommunicationCard);
