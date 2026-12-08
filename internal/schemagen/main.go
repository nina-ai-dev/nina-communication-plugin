// Copyright (c) 2026 ibnHatab. GPL-3.0 (LICENSE). The message definitions it reads are whatsmeow's (MPL-2.0, NOTICE).
//
// schemagen writes the module's protobuf schemas (plugin/schema.go): a FileDescriptorSet pruned from whatsmeow's own
// WhatsApp schemas to the messages and fields the module reads and writes. The module gives it to Nina (proto_schema)
// and speaks protobuf through her transcoder (proto_encode, proto_decode): data, not code (nina-live
// docs/design/messaging-layer.md §2.2). A field left out is skipped when read, so the pruned schema reads WhatsApp's
// whole messages. Run: go run ./internal/schemagen > plugin/schema.go (its test checks the file is current).
package main

import (
	"os"
)

func main() {
	b, err := Generate()
	if err != nil {
		os.Stderr.WriteString("schemagen: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Stdout.Write(b)
}
