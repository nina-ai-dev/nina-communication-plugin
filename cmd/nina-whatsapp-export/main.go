// nina-whatsapp-export takes the old process plugin's WhatsApp device (0.2.x: whatsmeow's whatsapp.db in its data
// folder) to the WASM module (0.3.0), so that it is the same linked device without linking again. Run it once, with
// the old plugin stopped (Nina off, or the plugin removed), before the module's first start:
//
//	nina-whatsapp-export -store ~/.local/share/nina/plugins-data/communication/whatsapp.db
//
// It writes wire-import.jsonl and whatsapp-import.json (mode 600) beside the store (or into -data); the module takes
// them at its first start. It prints counts only, never a key. The old store is left as it is: once the module is
// connected, delete it (it holds the device's keys).
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"

	"github.com/nina-ai-dev/nina-communication-plugin/export"
)

func main() {
	store := flag.String("store", "", "the old plugin's whatsapp.db")
	data := flag.String("data", "", "the plugin's data folder (default: the store's folder)")
	jid := flag.String("jid", "", "the device, when the store has several")
	flag.Parse()
	if *store == "" {
		fmt.Fprintln(os.Stderr, "nina-whatsapp-export -store PATH/whatsapp.db [-data FOLDER]")
		os.Exit(2)
	}
	if _, err := os.Stat(*store); err != nil {
		fmt.Fprintln(os.Stderr, "nina-whatsapp-export:", err)
		os.Exit(1)
	}
	if *data == "" {
		*data = filepath.Dir(*store)
	}
	db, err := sql.Open("sqlite", "file:"+*store+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		fmt.Fprintln(os.Stderr, "nina-whatsapp-export:", err)
		os.Exit(1)
	}
	defer db.Close()
	s, err := export.Export(context.Background(), db, *jid, *data)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nina-whatsapp-export:", err)
		os.Exit(1)
	}
	fmt.Println("exported", s)
	fmt.Println("into", filepath.Join(*data, export.WireFile), "and", filepath.Join(*data, export.AccountFile))
	fmt.Println("now start the module (plugin 0.3.0); once it is connected, delete", *store)
}
