package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestValidateOutgoingAcceptsEmptyBodyWithAttachments(t *testing.T) {
	atts := []*conduitv1.OutgoingAttachment{{FilePath: "/tmp/foto.png", MimeType: "image/png"}}

	body, err := validateOutgoing("   ", atts)
	if err != nil {
		t.Fatalf("un mensaje con adjuntos puede ir sin texto: %v", err)
	}
	if body != "" {
		t.Fatalf("body = %q, se esperaba vacío", body)
	}
}

func TestValidateOutgoingRejectsMessageWithoutTextOrAttachments(t *testing.T) {
	_, err := validateOutgoing("  ", nil)
	if err == nil {
		t.Fatal("se esperaba error para un mensaje sin texto ni adjuntos")
	}
	if !contains(err.Error(), "texto") || !contains(err.Error(), "adjunt") {
		t.Fatalf("el error debe ser accionable, got %q", err.Error())
	}
}

func TestValidateOutgoingKeepsTextOnlyMessages(t *testing.T) {
	body, err := validateOutgoing("  hola  ", nil)
	if err != nil {
		t.Fatalf("error inesperado: %v", err)
	}
	if body != "hola" {
		t.Fatalf("body = %q, se esperaba hola", body)
	}
}

func TestBuildInputMediaForImageUsesPhoto(t *testing.T) {
	file := &tg.InputFile{ID: 1, Parts: 1, Name: "foto.png"}

	media := buildInputMedia(file, "image/png", "foto.png")
	photo, ok := media.(*tg.InputMediaUploadedPhoto)
	if !ok {
		t.Fatalf("media = %T, se esperaba *tg.InputMediaUploadedPhoto", media)
	}
	if photo.File != file {
		t.Fatalf("el archivo subido no se propagó a la foto")
	}
}

func TestBuildInputMediaForGIFKeepsAnimation(t *testing.T) {
	file := &tg.InputFile{ID: 2, Parts: 1, Name: "loop.gif"}

	media := buildInputMedia(file, "image/gif", "loop.gif")
	doc := requireUploadedDocument(t, media)
	if doc.MimeType != "image/gif" {
		t.Fatalf("mime = %q", doc.MimeType)
	}
	if _, ok := attributeOf[*tg.DocumentAttributeAnimated](doc.Attributes); !ok {
		t.Fatal("un GIF debe conservar DocumentAttributeAnimated")
	}
	requireFilenameAttribute(t, doc.Attributes, "loop.gif")
}

func TestBuildInputMediaForVideoStreams(t *testing.T) {
	file := &tg.InputFile{ID: 3, Parts: 1, Name: "clip.mp4"}

	media := buildInputMedia(file, "video/mp4", "clip.mp4")
	doc := requireUploadedDocument(t, media)
	video, ok := attributeOf[*tg.DocumentAttributeVideo](doc.Attributes)
	if !ok {
		t.Fatal("un video debe llevar DocumentAttributeVideo")
	}
	if !video.SupportsStreaming {
		t.Fatal("el video debe permitir streaming")
	}
	requireFilenameAttribute(t, doc.Attributes, "clip.mp4")
}

func TestBuildInputMediaForAudioNamesTrack(t *testing.T) {
	file := &tg.InputFile{ID: 4, Parts: 1, Name: "nota.ogg"}

	media := buildInputMedia(file, "audio/ogg", "nota.ogg")
	doc := requireUploadedDocument(t, media)
	audio, ok := attributeOf[*tg.DocumentAttributeAudio](doc.Attributes)
	if !ok {
		t.Fatal("un audio debe llevar DocumentAttributeAudio")
	}
	if audio.Title != "nota.ogg" {
		t.Fatalf("title = %q, se esperaba nota.ogg", audio.Title)
	}
	if !audio.Voice {
		t.Fatal("audio/ogg debe tener Voice = true")
	}
	requireFilenameAttribute(t, doc.Attributes, "nota.ogg")

	// audio/ogg; codecs=opus también debe marcarse como nota de voz
	opusMedia := buildInputMedia(file, "audio/ogg; codecs=opus", "nota.ogg")
	opusDoc := requireUploadedDocument(t, opusMedia)
	opusAudio, ok := attributeOf[*tg.DocumentAttributeAudio](opusDoc.Attributes)
	if !ok || !opusAudio.Voice {
		t.Fatal("audio/ogg; codecs=opus debe tener Voice = true")
	}

	// audio/webm sin convertir es un audio regular para que Telegram no falle
	webmMedia := buildInputMedia(file, "audio/webm; codecs=opus", "nota.webm")
	webmDoc := requireUploadedDocument(t, webmMedia)
	webmAudio, ok := attributeOf[*tg.DocumentAttributeAudio](webmDoc.Attributes)
	if !ok {
		t.Fatal("audio/webm debe llevar DocumentAttributeAudio")
	}
	if webmAudio.Voice {
		t.Fatal("audio/webm directo no debe tener Voice = true antes de convertirse a ogg")
	}

	// audio/mpeg (música / archivo regular) no debe marcarse como nota de voz
	mp3Media := buildInputMedia(file, "audio/mpeg", "cancion.mp3")
	mp3Doc := requireUploadedDocument(t, mp3Media)
	mp3Audio, ok := attributeOf[*tg.DocumentAttributeAudio](mp3Doc.Attributes)
	if !ok {
		t.Fatal("audio/mpeg debe llevar DocumentAttributeAudio")
	}
	if mp3Audio.Voice {
		t.Fatal("audio/mpeg NO debe tener Voice = true")
	}
}

func TestBuildInputMediaForDocumentForcesFile(t *testing.T) {
	file := &tg.InputFile{ID: 5, Parts: 1, Name: "informe.pdf"}

	media := buildInputMedia(file, "application/pdf", "informe.pdf")
	doc := requireUploadedDocument(t, media)
	if !doc.ForceFile {
		t.Fatal("un documento genérico debe forzar ForceFile")
	}
	requireFilenameAttribute(t, doc.Attributes, "informe.pdf")
}

func TestDescribeIncomingPhotoPicksLargestSize(t *testing.T) {
	msg := mediaMessage(77, &tg.MessageMediaPhoto{Photo: &tg.Photo{
		ID:            9,
		AccessHash:    10,
		FileReference: []byte{1, 2},
		Sizes: []tg.PhotoSizeClass{
			&tg.PhotoSize{Type: "s", W: 90, H: 90, Size: 1200},
			&tg.PhotoSize{Type: "x", W: 1280, H: 720, Size: 98000},
			&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{3}},
		},
	}})

	media, location := describeIncomingMedia(msg)
	if media.fileName != "photo_77.jpg" {
		t.Fatalf("file_name = %q, se esperaba photo_77.jpg", media.fileName)
	}
	if media.mimeType != "image/jpeg" || media.contentType != "image" {
		t.Fatalf("mime/content_type = %q/%q", media.mimeType, media.contentType)
	}
	if media.size != 98000 {
		t.Fatalf("file_size = %d, se esperaba 98000", media.size)
	}

	photo, ok := location.(*tg.InputPhotoFileLocation)
	if !ok {
		t.Fatalf("location = %T, se esperaba *tg.InputPhotoFileLocation", location)
	}
	if photo.ThumbSize != "x" {
		t.Fatalf("thumb_size = %q, se esperaba el tamaño más grande", photo.ThumbSize)
	}
	if photo.ID != 9 || photo.AccessHash != 10 {
		t.Fatalf("la location perdió la identidad de la foto: %+v", photo)
	}
}

func TestDescribeIncomingDocumentUsesFilenameAndMime(t *testing.T) {
	msg := mediaMessage(88, &tg.MessageMediaDocument{Document: &tg.Document{
		ID:            3,
		AccessHash:    4,
		FileReference: []byte{5},
		MimeType:      "application/pdf",
		Size:          2048,
		Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeFilename{FileName: "informe.pdf"},
		},
	}})

	media, location := describeIncomingMedia(msg)
	if media.fileName != "informe.pdf" || media.contentType != "document" {
		t.Fatalf("fileName/content_type = %q/%q", media.fileName, media.contentType)
	}
	if media.size != 2048 {
		t.Fatalf("file_size = %d", media.size)
	}
	if media.storageName != "88_informe.pdf" {
		t.Fatalf("storage name = %q, debe incluir el id del mensaje", media.storageName)
	}
	doc, ok := location.(*tg.InputDocumentFileLocation)
	if !ok {
		t.Fatalf("location = %T, se esperaba *tg.InputDocumentFileLocation", location)
	}
	if doc.ID != 3 || doc.AccessHash != 4 {
		t.Fatalf("la location perdió la identidad del documento: %+v", doc)
	}
}

func TestDescribeIncomingDocumentFallsBackToMessageIDAndExtension(t *testing.T) {
	msg := mediaMessage(99, &tg.MessageMediaDocument{Document: &tg.Document{
		ID:       6,
		MimeType: "video/mp4",
		Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeVideo{SupportsStreaming: true},
		},
	}})

	media, _ := describeIncomingMedia(msg)
	if media.fileName != "99.mp4" {
		t.Fatalf("file_name = %q, se esperaba 99.mp4", media.fileName)
	}
	if media.contentType != "video" {
		t.Fatalf("content_type = %q, se esperaba video", media.contentType)
	}
}

func TestDescribeIncomingVoiceIsAudio(t *testing.T) {
	msg := mediaMessage(123, &tg.MessageMediaDocument{
		Voice: true,
		Document: &tg.Document{
			ID:       7,
			MimeType: "audio/ogg",
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeAudio{Voice: true},
			},
		},
	})

	media, _ := describeIncomingMedia(msg)
	if media.contentType != "audio" {
		t.Fatalf("content_type = %q, se esperaba audio", media.contentType)
	}
}

func TestDescribeIncomingIgnoresUnsupportedMedia(t *testing.T) {
	msg := mediaMessage(1, &tg.MessageMediaGeo{})
	media, location := describeIncomingMedia(msg)
	if media.found() || location != nil {
		t.Fatalf("una ubicación no debe convertirse en adjunto: %+v", media)
	}
}

func TestMessageEventEmitsPhotoAttachmentWithoutNetwork(t *testing.T) {
	p := NewTelegramPlugin()
	msg := mediaMessage(55, &tg.MessageMediaPhoto{Photo: &tg.Photo{
		ID:            11,
		AccessHash:    12,
		FileReference: []byte{13},
		Sizes:         []tg.PhotoSizeClass{&tg.PhotoSize{Type: "y", W: 800, H: 600, Size: 4321}},
	}})
	msg.PeerID = &tg.PeerUser{UserID: 2}
	msg.FromID = &tg.PeerUser{UserID: 2}

	event := p.messageEvent(msg, userRemoteID(2), kindUser)
	if event == nil {
		t.Fatal("una foto sin texto debe emitir evento")
	}
	if event.GetContentType() != "image" {
		t.Fatalf("content_type = %q, se esperaba image", event.GetContentType())
	}
	atts := event.GetAttachments()
	if len(atts) != 1 {
		t.Fatalf("attachments = %d, se esperaba 1", len(atts))
	}
	att := atts[0]
	if att.GetId() != "att-55" || att.GetFileName() != "photo_55.jpg" || att.GetMimeType() != "image/jpeg" {
		t.Fatalf("adjunto inesperado: %+v", att)
	}
	if att.GetDownloadStatus() != "remote_only" || att.GetLocalPath() != "" {
		t.Fatalf("el adjunto no se baja al recibir: %+v", att)
	}
	if att.GetFileSize() != 4321 {
		t.Fatalf("file_size = %d, se esperaba 4321", att.GetFileSize())
	}
	ref, err := parseMediaRef(att.GetRemoteRef())
	if err != nil || ref.Peer != userRemoteID(2) || ref.MsgID != 55 {
		t.Fatalf("remote_ref inválido: %q (%+v, %v)", att.GetRemoteRef(), ref, err)
	}
}

func TestMessageEventKeepsCaptionForMedia(t *testing.T) {
	p := NewTelegramPlugin()
	msg := mediaMessage(56, &tg.MessageMediaPhoto{Photo: &tg.Photo{
		Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "y", W: 10, H: 10, Size: 1}},
	}})
	msg.Message = "mirá esto"

	event := p.messageEvent(msg, userRemoteID(2), kindUser)
	if event == nil || event.GetBody() != "mirá esto" {
		t.Fatalf("el caption debe conservarse: %+v", event)
	}
	if event.GetContentType() != "image" {
		t.Fatalf("content_type = %q, se esperaba image", event.GetContentType())
	}
}

func TestMessageEventKeepsUnsupportedMediaAsText(t *testing.T) {
	p := NewTelegramPlugin()
	msg := mediaMessage(57, &tg.MessageMediaGeo{})
	msg.Message = "mi ubicación"

	event := p.messageEvent(msg, userRemoteID(2), kindUser)
	if event == nil {
		t.Fatal("no se emitió el mensaje de texto con ubicación")
	}
	if event.GetContentType() != "text" || len(event.GetAttachments()) != 0 {
		t.Fatalf("la ubicación debe quedar como texto: %+v", event)
	}
}

func mediaMessage(id int, media tg.MessageMediaClass) *tg.Message {
	return &tg.Message{ID: id, Media: media, Date: 1700000000}
}

func requireUploadedDocument(t *testing.T, media tg.InputMediaClass) *tg.InputMediaUploadedDocument {
	t.Helper()
	doc, ok := media.(*tg.InputMediaUploadedDocument)
	if !ok {
		t.Fatalf("media = %T, se esperaba *tg.InputMediaUploadedDocument", media)
	}
	return doc
}

func requireFilenameAttribute(t *testing.T, attrs []tg.DocumentAttributeClass, name string) {
	t.Helper()
	filename, ok := attributeOf[*tg.DocumentAttributeFilename](attrs)
	if !ok {
		t.Fatal("falta DocumentAttributeFilename")
	}
	if filename.FileName != name {
		t.Fatalf("file_name = %q, se esperaba %q", filename.FileName, name)
	}
}

// attributeOf busca un atributo concreto dentro de la lista TL.
func attributeOf[T tg.DocumentAttributeClass](attrs []tg.DocumentAttributeClass) (T, bool) {
	for _, attr := range attrs {
		if match, ok := attr.(T); ok {
			return match, true
		}
	}
	var zero T
	return zero, false
}

// El fallback a documento plano solo debe dispararse ante rechazos de formato,
// no ante errores de permisos o de red.
func TestIsMediaRejected(t *testing.T) {
	if !isMediaRejected(tgerr.New(400, "MEDIA_INVALID")) {
		t.Fatal("MEDIA_INVALID debería disparar el fallback")
	}
	if !isMediaRejected(tgerr.New(400, "VIDEO_CONTENT_TYPE_INVALID")) {
		t.Fatal("VIDEO_CONTENT_TYPE_INVALID debería disparar el fallback")
	}
	if isMediaRejected(tgerr.New(403, "CHAT_WRITE_FORBIDDEN")) {
		t.Fatal("un error de permisos no debe reintentarse como documento")
	}
	if isMediaRejected(nil) {
		t.Fatal("nil no es un rechazo de media")
	}
}

// Un archivo .md viaja como documento con MIME text/markdown. Telegram rechaza
// ese envío con MEDIA_FILE_INVALID, así que el MIME debe normalizarse y el
// fallback a documento plano debe cubrir ese código.
func TestOutgoingMimeTypeStripsParameters(t *testing.T) {
	att := &conduitv1.OutgoingAttachment{FilePath: "/tmp/notas.md", MimeType: "text/markdown; charset=utf-8"}
	if got := outgoingMimeType(att); got != "text/markdown" {
		t.Fatalf("outgoingMimeType = %q, se esperaba text/markdown", got)
	}
	plain := &conduitv1.OutgoingAttachment{FilePath: "/tmp/doc.pdf", MimeType: "application/pdf"}
	if got := outgoingMimeType(plain); got != "application/pdf" {
		t.Fatalf("outgoingMimeType = %q, se esperaba application/pdf", got)
	}
}

func TestIsMediaRejectedHandlesMediaFileInvalid(t *testing.T) {
	if !isMediaRejected(tgerr.New(400, "MEDIA_FILE_INVALID")) {
		t.Fatal("MEDIA_FILE_INVALID debería disparar el fallback a documento")
	}
}

func TestFallbackDocumentMediaUsesGenericMime(t *testing.T) {
	file := &tg.InputFile{ID: 3, Parts: 1, Name: "notas.md"}

	media := fallbackDocumentMedia(file, "notas.md")
	doc := requireUploadedDocument(t, media)
	if doc.MimeType != "application/octet-stream" {
		t.Fatalf("MimeType = %q, se esperaba application/octet-stream", doc.MimeType)
	}
	if !doc.ForceFile {
		t.Fatal("el fallback debe forzar el envío como archivo")
	}
	requireFilenameAttribute(t, doc.Attributes, "notas.md")
}

// fakeTelegramInvoker simula la API de Telegram para probar los reintentos de
// sendMedia/sendAlbum sin red: registra cada pedido y responde según el intento.
type fakeTelegramInvoker struct {
	sendMediaReqs      []*tg.MessagesSendMediaRequest
	sendMultiMediaReqs []*tg.MessagesSendMultiMediaRequest
	sendMediaFn        func(attempt int, req *tg.MessagesSendMediaRequest) (tg.UpdatesClass, error)
	sendMultiMediaFn   func(attempt int, req *tg.MessagesSendMultiMediaRequest) (tg.UpdatesClass, error)
}

func (f *fakeTelegramInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.UploadSaveFilePartRequest, *tg.UploadSaveBigFilePartRequest:
		var buf bin.Buffer
		if err := (&tg.BoolTrue{}).Encode(&buf); err != nil {
			return err
		}
		return output.Decode(&buf)
	case *tg.MessagesSendMediaRequest:
		f.sendMediaReqs = append(f.sendMediaReqs, req)
		updates, err := f.sendMediaFn(len(f.sendMediaReqs), req)
		if err != nil {
			return err
		}
		var buf bin.Buffer
		if err := updates.Encode(&buf); err != nil {
			return err
		}
		return output.Decode(&buf)
	case *tg.MessagesSendMultiMediaRequest:
		f.sendMultiMediaReqs = append(f.sendMultiMediaReqs, req)
		updates, err := f.sendMultiMediaFn(len(f.sendMultiMediaReqs), req)
		if err != nil {
			return err
		}
		var buf bin.Buffer
		if err := updates.Encode(&buf); err != nil {
			return err
		}
		return output.Decode(&buf)
	default:
		return fmt.Errorf("pedido RPC inesperado: %T", input)
	}
}

func fakeTelegramClient(inv *fakeTelegramInvoker) *telegram.Client {
	return telegram.NewClient(1, "hash", telegram.Options{
		NoUpdates: true,
		Middlewares: []telegram.Middleware{
			telegram.MiddlewareFunc(func(_ tg.Invoker) telegram.InvokeFunc {
				return inv.Invoke
			}),
		},
	})
}

func writeTempAttachment(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("escribiendo %s: %v", name, err)
	}
	return path
}

func mediaIDUpdates(id int) tg.UpdatesClass {
	return &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateMessageID{ID: id, RandomID: 1}}}
}

// Un .md rechazado con MEDIA_FILE_INVALID debe reintentarse una sola vez como
// documento binario genérico, conservando peer, caption y reply.
func TestSendMediaRetriesOnceAsGenericDocumentOnMediaFileInvalid(t *testing.T) {
	mdPath := writeTempAttachment(t, "notas.md", "# Hola\n")
	peer := &peerInfo{
		kind:    kindChannel,
		topicID: 42,
		peer:    &tg.InputPeerChannel{ChannelID: 100, AccessHash: 200},
	}
	newAtt := func() []*conduitv1.OutgoingAttachment {
		return []*conduitv1.OutgoingAttachment{
			{FilePath: mdPath, FileName: "notas.md", MimeType: "text/markdown; charset=utf-8"},
		}
	}

	t.Run("reintenta_y_conserva_campos", func(t *testing.T) {
		inv := &fakeTelegramInvoker{
			sendMediaFn: func(attempt int, _ *tg.MessagesSendMediaRequest) (tg.UpdatesClass, error) {
				if attempt == 1 {
					return nil, tgerr.New(400, "MEDIA_FILE_INVALID")
				}
				return mediaIDUpdates(501), nil
			},
		}

		id, err := NewTelegramPlugin().sendMedia(context.Background(), fakeTelegramClient(inv), peer, "caption md", newAtt(), 99, false, 0)
		if err != nil {
			t.Fatalf("sendMedia falló: %v", err)
		}
		if id != "501" {
			t.Fatalf("id = %q, se esperaba 501", id)
		}
		if len(inv.sendMediaReqs) != 2 {
			t.Fatalf("pedidos MessagesSendMedia = %d, se esperaban 2", len(inv.sendMediaReqs))
		}
		if firstDoc := requireUploadedDocument(t, inv.sendMediaReqs[0].Media); firstDoc.MimeType != "text/markdown" {
			t.Fatalf("MimeType del primer intento = %q, se esperaba text/markdown", firstDoc.MimeType)
		}
		fallbackDoc := requireUploadedDocument(t, inv.sendMediaReqs[1].Media)
		if fallbackDoc.MimeType != "application/octet-stream" || !fallbackDoc.ForceFile {
			t.Fatalf("documento del reintento = %+v, se esperaba application/octet-stream con ForceFile", fallbackDoc)
		}
		requireFilenameAttribute(t, fallbackDoc.Attributes, "notas.md")
		if inv.sendMediaReqs[1].Message != "caption md" {
			t.Fatalf("caption del reintento = %q, se esperaba caption md", inv.sendMediaReqs[1].Message)
		}
		if !reflect.DeepEqual(inv.sendMediaReqs[1].Peer, peer.peer) {
			t.Fatalf("peer del reintento = %#v, se esperaba %#v", inv.sendMediaReqs[1].Peer, peer.peer)
		}
		if wantReply := inputReplyTo(42, 99); !reflect.DeepEqual(inv.sendMediaReqs[1].ReplyTo, wantReply) {
			t.Fatalf("reply del reintento = %#v, se esperaba %#v", inv.sendMediaReqs[1].ReplyTo, wantReply)
		}
	})

	t.Run("no_reintenta_mas_de_una_vez_ni_traga_el_error", func(t *testing.T) {
		inv := &fakeTelegramInvoker{
			sendMediaFn: func(_ int, _ *tg.MessagesSendMediaRequest) (tg.UpdatesClass, error) {
				return nil, tgerr.New(400, "MEDIA_FILE_INVALID")
			},
		}

		if _, err := NewTelegramPlugin().sendMedia(context.Background(), fakeTelegramClient(inv), peer, "caption", newAtt(), 0, false, 0); err == nil {
			t.Fatal("se esperaba error cuando el reintento también falla")
		}
		if len(inv.sendMediaReqs) != 2 {
			t.Fatalf("pedidos MessagesSendMedia = %d, se esperaban 2", len(inv.sendMediaReqs))
		}
	})

	t.Run("no_reintenta_errores_de_permisos", func(t *testing.T) {
		inv := &fakeTelegramInvoker{
			sendMediaFn: func(_ int, _ *tg.MessagesSendMediaRequest) (tg.UpdatesClass, error) {
				return nil, tgerr.New(403, "CHAT_WRITE_FORBIDDEN")
			},
		}

		if _, err := NewTelegramPlugin().sendMedia(context.Background(), fakeTelegramClient(inv), peer, "caption", newAtt(), 0, false, 0); err == nil {
			t.Fatal("se esperaba el error CHAT_WRITE_FORBIDDEN")
		}
		if len(inv.sendMediaReqs) != 1 {
			t.Fatalf("pedidos MessagesSendMedia = %d, se esperaba 1", len(inv.sendMediaReqs))
		}
	})
}

// Un álbum con .md rechazado como media debe reintentarse una sola vez enviando
// todos los items como documentos binarios genéricos.
func TestSendAlbumRetriesOnceAsGenericDocuments(t *testing.T) {
	mdPath := writeTempAttachment(t, "notas.md", "# Album\n")
	pngPath := writeTempAttachment(t, "foto.png", "pngdata")
	peer := &peerInfo{
		kind:    kindChannel,
		topicID: 42,
		peer:    &tg.InputPeerChannel{ChannelID: 100, AccessHash: 200},
	}
	newAtts := func() []*conduitv1.OutgoingAttachment {
		return []*conduitv1.OutgoingAttachment{
			{FilePath: mdPath, FileName: "notas.md", MimeType: "text/markdown; charset=utf-8"},
			{FilePath: pngPath, FileName: "foto.png", MimeType: "image/png"},
		}
	}

	t.Run("reintenta_conservando_peer_reply_captions_e_id", func(t *testing.T) {
		inv := &fakeTelegramInvoker{
			sendMultiMediaFn: func(attempt int, _ *tg.MessagesSendMultiMediaRequest) (tg.UpdatesClass, error) {
				if attempt == 1 {
					return nil, tgerr.New(400, "MEDIA_FILE_INVALID")
				}
				return mediaIDUpdates(808), nil
			},
		}

		id, err := NewTelegramPlugin().sendMedia(context.Background(), fakeTelegramClient(inv), peer, "album caption", newAtts(), 99, false, 0)
		if err != nil {
			t.Fatalf("sendMedia(álbum) falló: %v", err)
		}
		if id != "808" {
			t.Fatalf("id = %q, se esperaba 808", id)
		}
		if len(inv.sendMultiMediaReqs) != 2 {
			t.Fatalf("pedidos MessagesSendMultiMedia = %d, se esperaban 2", len(inv.sendMultiMediaReqs))
		}
		second := inv.sendMultiMediaReqs[1]
		if !reflect.DeepEqual(second.Peer, peer.peer) {
			t.Fatalf("peer del reintento = %#v, se esperaba %#v", second.Peer, peer.peer)
		}
		if wantReply := inputReplyTo(42, 99); !reflect.DeepEqual(second.ReplyTo, wantReply) {
			t.Fatalf("reply del reintento = %#v, se esperaba %#v", second.ReplyTo, wantReply)
		}
		if len(second.MultiMedia) != 2 {
			t.Fatalf("items del reintento = %d, se esperaban 2", len(second.MultiMedia))
		}
		for i, wantName := range []string{"notas.md", "foto.png"} {
			doc := requireUploadedDocument(t, second.MultiMedia[i].Media)
			if doc.MimeType != "application/octet-stream" || !doc.ForceFile {
				t.Fatalf("item %d del reintento = %+v, se esperaba application/octet-stream con ForceFile", i, doc)
			}
			requireFilenameAttribute(t, doc.Attributes, wantName)
		}
		if second.MultiMedia[0].Message != "album caption" || second.MultiMedia[1].Message != "" {
			t.Fatalf("captions del reintento = [%q, %q], se esperaba [%q, %q]",
				second.MultiMedia[0].Message, second.MultiMedia[1].Message, "album caption", "")
		}
	})

	t.Run("no_reintenta_el_album_mas_de_una_vez", func(t *testing.T) {
		inv := &fakeTelegramInvoker{
			sendMultiMediaFn: func(_ int, _ *tg.MessagesSendMultiMediaRequest) (tg.UpdatesClass, error) {
				return nil, tgerr.New(400, "MEDIA_FILE_INVALID")
			},
		}

		if _, err := NewTelegramPlugin().sendMedia(context.Background(), fakeTelegramClient(inv), peer, "album caption", newAtts(), 99, false, 0); err == nil {
			t.Fatal("se esperaba error cuando el reintento del álbum también falla")
		}
		if len(inv.sendMultiMediaReqs) != 2 {
			t.Fatalf("pedidos MessagesSendMultiMedia = %d, se esperaban 2", len(inv.sendMultiMediaReqs))
		}
	})

	t.Run("no_reintenta_errores_de_permisos", func(t *testing.T) {
		inv := &fakeTelegramInvoker{
			sendMultiMediaFn: func(_ int, _ *tg.MessagesSendMultiMediaRequest) (tg.UpdatesClass, error) {
				return nil, tgerr.New(403, "CHAT_WRITE_FORBIDDEN")
			},
		}

		if _, err := NewTelegramPlugin().sendMedia(context.Background(), fakeTelegramClient(inv), peer, "album caption", newAtts(), 99, false, 0); err == nil {
			t.Fatal("se esperaba el error CHAT_WRITE_FORBIDDEN")
		}
		if len(inv.sendMultiMediaReqs) != 1 {
			t.Fatalf("pedidos MessagesSendMultiMedia = %d, se esperaba 1", len(inv.sendMultiMediaReqs))
		}
	})
}
