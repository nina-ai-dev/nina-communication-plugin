package main

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waCert"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWa6"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Keep is each message the module uses, with the fields it reads or writes. Enums they use are kept whole.
var Keep = map[string][]string{
	"WAWebProtobufsWa6.HandshakeMessage":              {"clientHello", "serverHello", "clientFinish"},
	"WAWebProtobufsWa6.HandshakeMessage.ClientHello":  {"ephemeral"},
	"WAWebProtobufsWa6.HandshakeMessage.ServerHello":  {"ephemeral", "static", "payload"},
	"WAWebProtobufsWa6.HandshakeMessage.ClientFinish": {"static", "payload"},
	"WAWebProtobufsWa6.ClientPayload": {"username", "passive", "userAgent", "webInfo", "connectType", "connectReason",
		"device", "devicePairingData", "lc", "pull", "lidDbMigrated"},
	"WAWebProtobufsWa6.ClientPayload.UserAgent": {"platform", "appVersion", "mcc", "mnc", "osVersion", "manufacturer",
		"device", "osBuildNumber", "releaseChannel", "localeLanguageIso6391", "localeCountryIso31661Alpha2"},
	"WAWebProtobufsWa6.ClientPayload.UserAgent.AppVersion": {"primary", "secondary", "tertiary"},
	"WAWebProtobufsWa6.ClientPayload.WebInfo":              {"webSubPlatform"},
	"WAWebProtobufsWa6.ClientPayload.DevicePairingRegistrationData": {"eRegid", "eKeytype", "eIdent", "eSkeyID",
		"eSkeyVal", "eSkeySig", "buildHash", "deviceProps"},

	"WACert.CertChain":                          {"leaf", "intermediate"},
	"WACert.CertChain.NoiseCertificate":         {"details", "signature"},
	"WACert.CertChain.NoiseCertificate.Details": {"serial", "issuerSerial", "key", "notBefore", "notAfter"},

	"WAAdv.ADVSignedDeviceIdentityHMAC": {"details", "HMAC", "accountType"},
	"WAAdv.ADVSignedDeviceIdentity":     {"details", "accountSignatureKey", "accountSignature", "deviceSignature"},
	"WAAdv.ADVDeviceIdentity":           {"rawID", "timestamp", "keyIndex", "accountType", "deviceType"},

	"WACompanionReg.DeviceProps":            {"os", "version", "platformType", "requireFullSync"},
	"WACompanionReg.DeviceProps.AppVersion": {"primary", "secondary", "tertiary"},

	"WAWebProtobufsE2E.Message": {"conversation", "senderKeyDistributionMessage", "imageMessage", "extendedTextMessage",
		"documentMessage", "audioMessage", "videoMessage", "protocolMessage", "stickerMessage", "deviceSentMessage",
		"viewOnceMessage", "ephemeralMessage", "documentWithCaptionMessage", "viewOnceMessageV2", "editedMessage",
		"viewOnceMessageV2Extension", "reactionMessage"},
	"WAWebProtobufsE2E.ContextInfo":                  {"stanzaID", "participant", "quotedMessage", "remoteJID", "mentionedJID"},
	"WAWebProtobufsE2E.ExtendedTextMessage":          {"text", "contextInfo"},
	"WAWebProtobufsE2E.ImageMessage":                 {"caption", "contextInfo"},
	"WAWebProtobufsE2E.VideoMessage":                 {"caption", "contextInfo"},
	"WAWebProtobufsE2E.AudioMessage":                 {"contextInfo"},
	"WAWebProtobufsE2E.DocumentMessage":              {"title", "fileName", "caption", "contextInfo"},
	"WAWebProtobufsE2E.StickerMessage":               {"contextInfo"},
	"WAWebProtobufsE2E.ReactionMessage":              {"text"},
	"WAWebProtobufsE2E.SenderKeyDistributionMessage": {"groupID", "axolotlSenderKeyDistributionMessage"},
	"WAWebProtobufsE2E.DeviceSentMessage":            {"destinationJID", "message", "phash"},
	"WAWebProtobufsE2E.FutureProofMessage":           {"message"},
	"WAWebProtobufsE2E.ProtocolMessage":              {"type", "historySyncNotification"},
	"WAWebProtobufsE2E.HistorySyncNotification":      {"syncType"},
}

var files = []protoreflect.FileDescriptor{
	waWa6.File_waWa6_WAWebProtobufsWa6_proto,
	waCert.File_waCert_WACert_proto,
	waAdv.File_waAdv_WAAdv_proto,
	waCompanionReg.File_waCompanionReg_WACompanionReg_proto,
	waE2E.File_waE2E_WAWebProtobufsE2E_proto,
}

// Generate is plugin/schema.go's text.
func Generate() ([]byte, error) {
	used := map[string]bool{}
	var set descriptorpb.FileDescriptorSet
	for _, fd := range files {
		fp := protodesc.ToFileDescriptorProto(fd)
		out := &descriptorpb.FileDescriptorProto{Name: fp.Name, Package: fp.Package, Syntax: fp.Syntax}
		pkg := fp.GetPackage()
		var err error
		if out.MessageType, err = prune(pkg, fp.MessageType, used); err != nil {
			return nil, err
		}
		set.File = append(set.File, out)
	}
	for name := range Keep {
		if !used[name] {
			return nil, fmt.Errorf("%s: no such message", name)
		}
	}
	// enums kept whole: those the kept fields name, wherever they are
	for _, f := range set.File {
		src := protodesc.ToFileDescriptorProto(fileOf(f.GetName()))
		f.EnumType = enumsUsed(f.GetPackage(), src.EnumType, set.File)
		keepNestedEnums(f.GetPackage(), f.MessageType, src.MessageType, set.File)
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(&set)
	if err != nil {
		return nil, err
	}
	var w bytes.Buffer
	w.WriteString("// Code generated by internal/schemagen from whatsmeow's WhatsApp schemas (MPL-2.0, NOTICE); DO NOT EDIT.\n\n")
	w.WriteString("package plugin\n\n")
	w.WriteString("// schema is the module's FileDescriptorSet (" + strconv.Itoa(len(b)) + " bytes): " +
		"whatsmeow's waWa6, waCert, waAdv, waCompanionReg and waE2E pruned to what it uses.\n")
	w.WriteString("const schema = \"")
	for i, c := range b {
		if i > 0 && i%40 == 0 {
			w.WriteString("\" +\n\t\"")
		}
		fmt.Fprintf(&w, "\\x%02x", c)
	}
	w.WriteString("\"\n")
	return w.Bytes(), nil
}

func fileOf(name string) protoreflect.FileDescriptor {
	for _, fd := range files {
		if fd.Path() == name {
			return fd
		}
	}
	return nil
}

// prune keeps the messages of Keep (and the messages holding them), with their kept fields.
func prune(scope string, msgs []*descriptorpb.DescriptorProto, used map[string]bool) ([]*descriptorpb.DescriptorProto, error) {
	var out []*descriptorpb.DescriptorProto
	for _, m := range msgs {
		full := scope + "." + m.GetName()
		nested, err := prune(full, m.NestedType, used)
		if err != nil {
			return nil, err
		}
		fields, kept := Keep[full]
		if !kept && len(nested) == 0 {
			continue
		}
		pm := &descriptorpb.DescriptorProto{Name: m.Name, NestedType: nested}
		for _, name := range fields {
			var f *descriptorpb.FieldDescriptorProto
			for _, g := range m.Field {
				if g.GetName() == name {
					f = proto.Clone(g).(*descriptorpb.FieldDescriptorProto)
				}
			}
			if f == nil {
				return nil, fmt.Errorf("%s has no field %s", full, name)
			}
			f.OneofIndex = nil // oneofs are not kept (a kept field stands alone)
			f.Proto3Optional = nil
			if f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_MESSAGE {
				if _, ok := Keep[strings.TrimPrefix(f.GetTypeName(), ".")]; !ok {
					return nil, fmt.Errorf("%s.%s is a %s, not kept", full, name, f.GetTypeName())
				}
			}
			pm.Field = append(pm.Field, f)
		}
		sort.Slice(pm.Field, func(i, j int) bool { return pm.Field[i].GetNumber() < pm.Field[j].GetNumber() })
		if kept {
			used[full] = true
		}
		out = append(out, pm)
	}
	return out, nil
}

// enumRefs: every enum type the kept fields name.
func enumRefs(files []*descriptorpb.FileDescriptorProto) map[string]bool {
	refs := map[string]bool{}
	var walk func([]*descriptorpb.DescriptorProto)
	walk = func(ms []*descriptorpb.DescriptorProto) {
		for _, m := range ms {
			for _, f := range m.Field {
				if f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_ENUM {
					refs[strings.TrimPrefix(f.GetTypeName(), ".")] = true
				}
			}
			walk(m.NestedType)
		}
	}
	for _, f := range files {
		walk(f.MessageType)
	}
	return refs
}

func enumsUsed(scope string, enums []*descriptorpb.EnumDescriptorProto, all []*descriptorpb.FileDescriptorProto) []*descriptorpb.EnumDescriptorProto {
	refs := enumRefs(all)
	var out []*descriptorpb.EnumDescriptorProto
	for _, e := range enums {
		if refs[scope+"."+e.GetName()] {
			out = append(out, e)
		}
	}
	return out
}

// keepNestedEnums copies into each kept message the enums nested in it that kept fields name.
func keepNestedEnums(scope string, kept, src []*descriptorpb.DescriptorProto, all []*descriptorpb.FileDescriptorProto) {
	for _, m := range kept {
		full := scope + "." + m.GetName()
		for _, s := range src {
			if s.GetName() != m.GetName() {
				continue
			}
			m.EnumType = enumsUsed(full, s.EnumType, all)
			keepNestedEnums(full, m.NestedType, s.NestedType, all)
		}
	}
}
