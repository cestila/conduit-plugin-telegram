package main

import (
	"strings"
	"testing"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/tg"
)

func TestTelegramEntitiesToProtoMapping(t *testing.T) {
	text := "hola mundo link @ana"
	entities := []tg.MessageEntityClass{
		&tg.MessageEntityBold{Offset: 0, Length: 4},
		&tg.MessageEntityItalic{Offset: 5, Length: 5},
		&tg.MessageEntityPre{Offset: 0, Length: 1, Language: "go"},
		&tg.MessageEntityTextURL{Offset: 11, Length: 4, URL: "https://example.com/x"},
		&tg.MessageEntityURL{Offset: 11, Length: 4},
		&tg.MessageEntityMention{Offset: 16, Length: 4},
		&tg.MessageEntitySpoiler{Offset: 5, Length: 2},
		&tg.MessageEntityMentionName{Offset: 0, Length: 4, UserID: 100200300},
	}
	got := telegramEntitiesToProto(entities, text)
	if len(got) != len(entities) {
		t.Fatalf("esperaba %d entidades, obtuve %d", len(entities), len(got))
	}
	if got[0].GetKind() != "bold" || got[0].GetOffset() != 0 || got[0].GetLength() != 4 {
		t.Fatalf("bold mal mapeada: %+v", got[0])
	}
	if got[1].GetKind() != "italic" || got[2].GetKind() != "pre" || got[2].GetLanguage() != "go" {
		t.Fatalf("italic/pre mal mapeadas: %+v %+v", got[1], got[2])
	}
	if got[3].GetKind() != "text_link" || got[3].GetUrl() != "https://example.com/x" {
		t.Fatalf("text_link mal mapeada: %+v", got[3])
	}
	if got[4].GetKind() != "url" || got[4].GetUrl() != "link" {
		t.Fatalf("url debía llevar el texto como url: %+v", got[4])
	}
	if got[5].GetKind() != "mention" || got[5].GetMention() != "@ana" {
		t.Fatalf("mention mal mapeada: %+v", got[5])
	}
	if got[6].GetKind() != "spoiler" {
		t.Fatalf("spoiler mal mapeada: %+v", got[6])
	}
	if got[7].GetKind() != "text_mention" || got[7].GetUserId() != userRemoteID(100200300) {
		t.Fatalf("text_mention mal mapeada: %+v", got[7])
	}
	if telegramEntitiesToProto(nil, text) != nil {
		t.Fatalf("sin entidades debe devolver nil")
	}
}

func TestParseMarkdownEntities(t *testing.T) {
	plain, entities := parseMarkdownEntities("**negrita** y `code` ~~tachado~~ __sub__ ||spoiler|| *it*")
	if plain != "negrita y code tachado sub spoiler it" {
		t.Fatalf("texto plano inesperado: %q", plain)
	}
	wantKinds := []string{"bold", "code", "strike", "underline", "spoiler", "italic"}
	if len(entities) != len(wantKinds) {
		t.Fatalf("esperaba %d entidades, hay %d", len(wantKinds), len(entities))
	}
	for i, want := range wantKinds {
		got := telegramEntitiesToProto([]tg.MessageEntityClass{entities[i]}, plain)
		if len(got) != 1 || got[0].GetKind() != want {
			t.Fatalf("entidad %d: quería %s, obtuve %+v", i, want, got)
		}
	}
	// Offsets en UTF-16: "negrita y " = 10; bold 0..7; code en 10..14.
	bold := entities[0].(*tg.MessageEntityBold)
	if bold.Offset != 0 || bold.Length != 7 {
		t.Fatalf("offsets de bold inesperados: %+v", bold)
	}
	code := entities[1].(*tg.MessageEntityCode)
	if code.Offset != 10 || code.Length != 4 {
		t.Fatalf("offsets de code inesperados: %+v", code)
	}

	// Bloque de código con lenguaje: el lenguaje se quita del texto y viaja en la entidad.
	prePlain, preEntities := parseMarkdownEntities("```go\nfmt.Println(1)\n```")
	if prePlain != "fmt.Println(1)" {
		t.Fatalf("texto plano del pre inesperado: %q", prePlain)
	}
	if len(preEntities) != 1 {
		t.Fatalf("esperaba 1 entidad pre, hay %d", len(preEntities))
	}
	pre, ok := preEntities[0].(*tg.MessageEntityPre)
	if !ok || pre.Language != "go" || pre.Offset != 0 || pre.Length != utf16Len("fmt.Println(1)") {
		t.Fatalf("entidad pre inesperada: %+v", preEntities[0])
	}

	// Marcadores sueltos quedan como texto literal.
	loosePlain, looseEntities := parseMarkdownEntities("texto **suelto")
	if loosePlain != "texto **suelto" || len(looseEntities) != 0 {
		t.Fatalf("marcadores sueltos debían quedar literales: %q %+v", loosePlain, looseEntities)
	}
}

func TestIncomingMediaRichMetadata(t *testing.T) {
	photo := &tg.Photo{Sizes: []tg.PhotoSizeClass{
		&tg.PhotoSize{Type: "m", W: 100, H: 50, Size: 1000},
		&tg.PhotoSize{Type: "x", W: 800, H: 600, Size: 5000},
	}}
	info, _ := describeIncomingPhoto(7, &tg.MessageMediaPhoto{Spoiler: true, Photo: photo})
	if !info.hasSpoiler || info.width != 800 || info.height != 600 {
		t.Fatalf("foto sin metadata rica: %+v", info)
	}

	doc := &tg.Document{
		ID: 55, MimeType: "audio/ogg", Size: 1234,
		Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeAudio{Voice: true, Duration: 12, Waveform: []byte{0, 31}},
			&tg.DocumentAttributeFilename{FileName: "nota.ogg"},
		},
	}
	voiceInfo, _ := describeIncomingDocument(8, &tg.MessageMediaDocument{Document: doc, Voice: true})
	if !voiceInfo.isVoice || voiceInfo.durationSeconds != 12 || voiceInfo.contentType != "audio" {
		t.Fatalf("nota de voz sin metadata rica: %+v", voiceInfo)
	}
	if len(voiceInfo.waveform) != 2 || voiceInfo.waveform[0] != 0 || voiceInfo.waveform[1] != 100 {
		t.Fatalf("waveform debía normalizarse 0..100: %+v", voiceInfo.waveform)
	}

	videoDoc := &tg.Document{
		ID: 56, MimeType: "video/mp4", Size: 9999,
		Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeVideo{Duration: 3.4, W: 640, H: 360},
		},
	}
	videoInfo, _ := describeIncomingDocument(9, &tg.MessageMediaDocument{Document: videoDoc, Spoiler: true})
	if videoInfo.durationSeconds != 3 || videoInfo.width != 640 || videoInfo.height != 360 || !videoInfo.hasSpoiler {
		t.Fatalf("video sin metadata rica: %+v", videoInfo)
	}

	gifDoc := &tg.Document{
		ID: 57, MimeType: "image/gif", Size: 10,
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeAnimated{}},
	}
	gifInfo, _ := describeIncomingDocument(10, &tg.MessageMediaDocument{Document: gifDoc})
	if !gifInfo.isAnimated {
		t.Fatalf("GIF debía marcarse animado: %+v", gifInfo)
	}
}

func TestOutgoingLocationAndContactMedia(t *testing.T) {
	geo, ok := buildOutgoingGeoMedia(&conduitv1.ProtoLocation{Latitude: -34.6, Longitude: -58.38}).(*tg.InputMediaGeoPoint)
	if !ok || geo.GeoPoint == nil {
		t.Fatalf("media de ubicación inesperado: %T", geo)
	}
	point := geo.GeoPoint.(*tg.InputGeoPoint)
	if point.Lat != -34.6 || point.Long != -58.38 {
		t.Fatalf("coordenadas inesperadas: %+v", point)
	}
	contactMedia, ok := buildOutgoingContactMedia(&conduitv1.ProtoSharedContact{DisplayName: "Ana Pérez", PhoneNumber: "+5491100000001"}).(*tg.InputMediaContact)
	if !ok {
		t.Fatalf("media de contacto inesperado")
	}
	if contactMedia.FirstName != "Ana" || contactMedia.LastName != "Pérez" || contactMedia.PhoneNumber != "+5491100000001" {
		t.Fatalf("contacto inesperado: %+v", contactMedia)
	}
	if !strings.Contains(contactMedia.Vcard, "FN:Ana Pérez") || !strings.Contains(contactMedia.Vcard, "TEL;TYPE=CELL:+5491100000001") {
		t.Fatalf("vcard generada incompleta: %q", contactMedia.Vcard)
	}
}
