// Package moduletest runs the module as Nina loads it (nina-live's wasmplug, the module built for wasip1) against a
// fake WhatsApp server (internal/fakewa) and people of whatsmeow's Signal stores: linking, messages both ways,
// reconnecting, unlinking, the old store's migration. No real server, no real number.
package moduletest
