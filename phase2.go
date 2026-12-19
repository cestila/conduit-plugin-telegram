package main

import (
	"context"
	"fmt"
	"math/rand"
	"strconv"
	"strings"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/tg"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// handleReadOutbox traduce la lectura de nuestros salientes por el contacto.
// Emite messages.read_outbox con el max_id para que el core marque todos los
// mensajes salientes hasta ese id como leídos.
func (p *TelegramPlugin) handleReadOutbox(peer tg.PeerClass, maxID int) {
	if peer == nil || maxID <= 0 {
		return
	}
	remoteID, _, _ := remoteIDForPeer(peer)
	if remoteID == "" {
		return
	}
	p.emit(&conduitv1.PluginEvent{
		EventType:       "messages.read_outbox",
		RemoteMessageId: strconv.Itoa(maxID),
		ChatJid:         remoteID,
		RemoteSenderId:  remoteID,
	})
}

// handlePinnedMessages publica los cambios de mensajes fijados en vivo.
func (p *TelegramPlugin) handlePinnedMessages(peer tg.PeerClass, ids []int, pinned bool) {
	if peer == nil || len(ids) == 0 {
		return
	}
	remoteID, _, _ := remoteIDForPeer(peer)
	if remoteID == "" {
		return
	}
	for _, id := range ids {
		p.emit(&conduitv1.PluginEvent{
			EventType:       "message.pinned",
			RemoteMessageId: strconv.Itoa(id),
			ChatJid:         remoteID,
			RemoteSenderId:  remoteID,
			IsPinned:        pinned,
		})
	}
}

// handleTyping traduce las acciones "escribiendo/grabando" al stream del core.
func (p *TelegramPlugin) handleTyping(chatID string, action tg.SendMessageActionClass) {
	if chatID == "" {
		return
	}
	state := "typing"
	switch action.(type) {
	case *tg.SendMessageCancelAction:
		state = "cancel"
	case *tg.SendMessageRecordAudioAction:
		state = "recording_audio"
	case *tg.SendMessageUploadPhotoAction:
		state = "uploading_photo"
	case *tg.SendMessageUploadDocumentAction:
		state = "uploading_document"
	}
	p.emit(&conduitv1.PluginEvent{
		EventType:      "chat.typing",
		ChatJid:        chatID,
		RemoteSenderId: chatID,
		TypingState:    state,
	})
}

// handleUserStatus traduce online/última vez al stream del core.
func (p *TelegramPlugin) handleUserStatus(userID int64, status tg.UserStatusClass) {
	remoteID := userRemoteID(userID)
	event := &conduitv1.PluginEvent{
		EventType:      "user.presence",
		ChatJid:        remoteID,
		RemoteSenderId: remoteID,
		PresenceStatus: "offline",
	}
	switch s := status.(type) {
	case *tg.UserStatusOnline:
		event.PresenceStatus = "online"
	case *tg.UserStatusOffline:
		event.PresenceStatus = "last_seen"
		event.PresenceLastSeenUnix = int64(s.WasOnline)
	case *tg.UserStatusRecently:
		event.PresenceStatus = "last_seen"
	case *tg.UserStatusLastWeek:
		event.PresenceStatus = "last_seen"
	case *tg.UserStatusLastMonth:
		event.PresenceStatus = "last_seen"
	}
	p.emit(event)
}

// ForwardMessage reenvía mensajes de forma nativa con messages.forwardMessages.
func (p *TelegramPlugin) ForwardMessage(ctx context.Context, req *conduitv1.PluginForwardMessageRequest) (*conduitv1.PluginForwardMessageResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	peer := p.lookupPeer(req.GetRemoteChatId())
	if peer == nil {
		return &conduitv1.PluginForwardMessageResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	fromPeer := peer.peer
	if srcChat := strings.TrimSpace(req.GetRemoteSourceChatId()); srcChat != "" {
		if src := p.lookupPeer(srcChat); src != nil {
			fromPeer = src.peer
		}
	}
	var ids []int
	for _, raw := range req.GetRemoteMessageIds() {
		if id, err := strconv.Atoi(raw); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return &conduitv1.PluginForwardMessageResponse{Success: false, ErrorMessage: "sin mensajes válidos para reenviar"}, nil
	}
	updates, err := client.API().MessagesForwardMessages(ctx, &tg.MessagesForwardMessagesRequest{
		FromPeer:   fromPeer,
		ID:         ids,
		RandomID:   randomIDs(len(ids)),
		ToPeer:     peer.peer,
		Silent:     req.GetSilent(),
		DropAuthor: req.GetDropAuthor(),
	})
	if err != nil {
		return &conduitv1.PluginForwardMessageResponse{Success: false, ErrorMessage: fmt.Sprintf("error reenviando en Telegram: %v", err)}, nil
	}
	newIDs := forwardedMessageIDs(updates)
	if len(newIDs) == 0 {
		return &conduitv1.PluginForwardMessageResponse{Success: false, ErrorMessage: "Telegram no devolvió los ids reenviados"}, nil
	}
	return &conduitv1.PluginForwardMessageResponse{Success: true, RemoteMessageIds: newIDs}, nil
}

func randomIDs(n int) []int64 {
	out := make([]int64, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, rand.Int63())
	}
	return out
}

func forwardedMessageIDs(updates tg.UpdatesClass) []string {
	var out []string
	for _, inner := range innerUpdates(updates) {
		switch u := inner.(type) {
		case *tg.UpdateMessageID:
			if u.ID != 0 {
				out = append(out, strconv.Itoa(u.ID))
			}
		case *tg.UpdateNewMessage:
			if m, ok := u.Message.(*tg.Message); ok && m != nil {
				out = append(out, strconv.Itoa(m.ID))
			}
		case *tg.UpdateNewChannelMessage:
			if m, ok := u.Message.(*tg.Message); ok && m != nil {
				out = append(out, strconv.Itoa(m.ID))
			}
		}
	}
	return out
}

// SendChatAction envía "escribiendo/grabando/subiendo" con messages.setTyping.
func (p *TelegramPlugin) SendChatAction(ctx context.Context, req *conduitv1.PluginChatActionRequest) (*conduitv1.PluginChatActionResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	peer := p.lookupPeer(req.GetRemoteChatId())
	if peer == nil {
		return &conduitv1.PluginChatActionResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	var action tg.SendMessageActionClass
	switch strings.ToLower(strings.TrimSpace(req.GetAction())) {
	case "typing", "uploading_photo", "uploading_document":
		action = &tg.SendMessageTypingAction{}
	case "recording_audio":
		action = &tg.SendMessageRecordAudioAction{}
	case "cancel", "paused":
		action = &tg.SendMessageCancelAction{}
	default:
		return &conduitv1.PluginChatActionResponse{Success: false, ErrorMessage: "acción de chat no soportada: " + req.GetAction()}, nil
	}
	if _, err := client.API().MessagesSetTyping(ctx, &tg.MessagesSetTypingRequest{Peer: peer.peer, Action: action}); err != nil {
		return &conduitv1.PluginChatActionResponse{Success: false, ErrorMessage: fmt.Sprintf("error enviando acción de chat a Telegram: %v", err)}, nil
	}
	return &conduitv1.PluginChatActionResponse{Success: true}, nil
}

// SaveDraft sincroniza el borrador con messages.saveDraft (borrador en la nube).
func (p *TelegramPlugin) SaveDraft(ctx context.Context, req *conduitv1.PluginSaveDraftRequest) (*conduitv1.PluginSaveDraftResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	peer := p.lookupPeer(req.GetRemoteChatId())
	if peer == nil {
		return &conduitv1.PluginSaveDraftResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	save := &tg.MessagesSaveDraftRequest{Peer: peer.peer, Message: req.GetBody()}
	if reply := strings.TrimSpace(req.GetReplyToMessageId()); reply != "" {
		if id, err := strconv.Atoi(reply); err == nil && id > 0 {
			save.ReplyTo = &tg.InputReplyToMessage{ReplyToMsgID: id}
		}
	}
	if _, err := client.API().MessagesSaveDraft(ctx, save); err != nil {
		return &conduitv1.PluginSaveDraftResponse{Success: false, ErrorMessage: fmt.Sprintf("error guardando borrador en Telegram: %v", err)}, nil
	}
	return &conduitv1.PluginSaveDraftResponse{Success: true}, nil
}

// ClearDraft borra el borrador en la nube guardando uno vacío.
func (p *TelegramPlugin) ClearDraft(ctx context.Context, req *conduitv1.PluginClearDraftRequest) (*conduitv1.PluginClearDraftResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	peer := p.lookupPeer(req.GetRemoteChatId())
	if peer == nil {
		return &conduitv1.PluginClearDraftResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	if _, err := client.API().MessagesSaveDraft(ctx, &tg.MessagesSaveDraftRequest{Peer: peer.peer, Message: ""}); err != nil {
		return &conduitv1.PluginClearDraftResponse{Success: false, ErrorMessage: fmt.Sprintf("error borrando borrador en Telegram: %v", err)}, nil
	}
	return &conduitv1.PluginClearDraftResponse{Success: true}, nil
}
