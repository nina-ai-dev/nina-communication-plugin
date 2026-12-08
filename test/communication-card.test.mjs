// node --test test/*.test.mjs — the plugin's card (web/communication-card.js): the one WhatsApp card on every Nina (the maintainer,
// 2026-12-09), its groups on her screen as her settings keep them (whatsapp_show), backed by the module's /ui/ routes.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = readFileSync(new URL("../web/communication-card.js", import.meta.url), "utf8");
const part = src.slice(src.indexOf("const same ="), src.indexOf("class NinaCommunicationCard"));
const { groupRows, toggled } = new Function(`${part}; return { groupRows, toggled };`)();
const ui = readFileSync(new URL("../plugin/ui.go", import.meta.url), "utf8");

test("its groups listed, ticked as her settings show them (without case), a shown one it left kept to be unticked", () => {
  assert.deepEqual(groupRows(["Allotment", "Book club"], ["book club ", "Office"], ""), [
    { name: "Allotment", on: false, gone: false },
    { name: "Book club", on: true, gone: false },
    { name: "Office", on: true, gone: true }]);
  assert.deepEqual(groupRows([], null, ""), []);
  assert.deepEqual(groupRows(null, ["", "  "], ""), [], "no empty names");
});

test("the filter keeps the groups with it in their name", () => {
  assert.deepEqual(groupRows(["Allotment", "Book club"], [], " BOOK").map((g) => g.name), ["Book club"]);
  assert.deepEqual(groupRows(["Allotment"], [], "zz"), []);
});

test("a group ticked or not: once, by its name", () => {
  assert.deepEqual(toggled(["Office"], "Book club", true), ["Office", "Book club"]);
  assert.deepEqual(toggled(["Office", "book club"], "Book club", true), ["Office", "Book club"]);
  assert.deepEqual(toggled(["Office", "book club"], "Book club", false), ["Office"]);
  assert.deepEqual(toggled(undefined, "Office", false), []);
});

test("its groups from the module's own routes, the groups shown into her settings, its state heard as events", () => {
  for (const path of ["/ui/state", "/ui/groups", "/ui/groups-refresh"]) {
    assert.match(src, new RegExp(`call\\("${path}"`), `the card calls ${path}`);
    assert.match(ui, new RegExp(`case [^\\n]*"${path}"`), `the module answers ${path}`);
  }
  assert.match(src, /action: "whatsapp_show", arg: names\.join\(", "\)/, "Save: her settings' whatsapp_show");
  assert.match(src, /e\.event === "whatsapp_groups"/);
  assert.match(ui, /"kind":"whatsapp_groups"/);
  assert.match(src, /e\.ev === "settings"\) return this\.shownBy\(e\.whatsapp_show/);
  assert.match(src, /Read her groups again/);
});

test("it waits for her cards' script by a card that stays (not the retired nina-whatsapp-card)", () => {
  assert.match(src, /^await customElements\.whenDefined\("nina-chat-card"\)/m);
  assert.doesNotMatch(src, /whenDefined\("nina-whatsapp-card"\)/);
  const cards = JSON.parse(readFileSync(new URL("../web/cards.json", import.meta.url), "utf8"));
  assert.deepEqual(cards.settings, [["nina-communication-card", { settings: true }]]);
});
