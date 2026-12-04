package whatsapp

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// TestLatestIsEachChatsNewest: "any new messages?": each chat someone else wrote in since then, by its newest
// message from them, the newest chat first; her own messages and older chats are not new.
func TestLatestIsEachChatsNewest(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "wa.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE nina_messages (id TEXT, chat TEXT, chat_name TEXT, sender TEXT, sender_name TEXT,
		at INTEGER, text TEXT, kind TEXT, from_me INTEGER, addressed INTEGER, PRIMARY KEY (chat, id))`); err != nil {
		t.Fatal(err)
	}
	c := &Client{db: db}
	now := time.Now()
	for _, m := range []Msg{
		{ID: "1", Chat: "fam", ChatName: "Family", SenderName: "Ana", At: now.Add(-3 * time.Hour), Text: "dinner at 8?", Kind: "text"},
		{ID: "2", Chat: "fam", ChatName: "Family", SenderName: "Dan", At: now.Add(-time.Hour), Text: "yes", Kind: "text"},
		{ID: "3", Chat: "fam", ChatName: "Family", At: now.Add(-30 * time.Minute), Text: "noted", Kind: "text", FromMe: true},
		{ID: "4", Chat: "off", ChatName: "Office", SenderName: "Ion", At: now.Add(-2 * time.Hour), Text: "build is green", Kind: "text"},
		{ID: "5", Chat: "old", ChatName: "Old", SenderName: "Eva", At: now.Add(-50 * time.Hour), Text: "hi", Kind: "text"},
	} {
		c.keep(m)
	}
	got := c.Latest(now.Add(-24*time.Hour), 10)
	if len(got) != 2 || got[0].ChatName != "Family" || got[0].Text != "yes" || got[1].ChatName != "Office" {
		t.Fatalf("latest: %+v", got)
	}
}
