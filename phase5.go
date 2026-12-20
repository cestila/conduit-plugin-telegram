package main

import (
	"context"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func remoteIDForChannel(id int64) string {
	return fmt.Sprintf("-100%d", id)
}

func (p *TelegramPlugin) currentAPI() (*tg.Client, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.FailedPrecondition, "el plugin de Telegram no está conectado")
	}
	return client.API(), nil
}

// CreateGroup crea un grupo básico con los contactos indicados.
func (p *TelegramPlugin) CreateGroup(ctx context.Context, req *conduitv1.PluginCreateGroupRequest) (*conduitv1.PluginCreateGroupResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(req.GetTitle())
	if title == "" {
		return nil, status.Error(codes.InvalidArgument, "title es obligatorio")
	}
	var users []tg.InputUserClass
	for _, rid := range req.GetParticipantRemoteIds() {
		peer := p.lookupPeer(strings.TrimSpace(rid))
		if peer == nil {
			return &conduitv1.PluginCreateGroupResponse{Success: false, ErrorMessage: fmt.Sprintf("contacto de Telegram desconocido: %s", rid)}, nil
		}
		user := inputUserFor(peer)
		if user == nil {
			return &conduitv1.PluginCreateGroupResponse{Success: false, ErrorMessage: fmt.Sprintf("usuario inválido: %s", rid)}, nil
		}
		users = append(users, user)
	}
	if len(users) == 0 {
		return &conduitv1.PluginCreateGroupResponse{Success: false, ErrorMessage: "un grupo necesita al menos un participante"}, nil
	}
	invited, err := api.MessagesCreateChat(ctx, &tg.MessagesCreateChatRequest{Users: users, Title: title})
	if err != nil {
		return &conduitv1.PluginCreateGroupResponse{Success: false, ErrorMessage: fmt.Sprintf("error creando el grupo: %v", err)}, nil
	}
	remoteID := extractCreatedChatID(invited.Updates)
	if remoteID == "" {
		return &conduitv1.PluginCreateGroupResponse{Success: false, ErrorMessage: "Telegram no devolvió el id del grupo creado"}, nil
	}
	if desc := strings.TrimSpace(req.GetDescription()); desc != "" {
		if peer := p.lookupPeer(remoteID); peer != nil {
			_, _ = api.MessagesEditChatAbout(ctx, &tg.MessagesEditChatAboutRequest{Peer: peer.peer, About: desc})
		}
	}
	return &conduitv1.PluginCreateGroupResponse{Success: true, RemoteChatId: remoteID, Title: title}, nil
}

func extractCreatedChatID(updates tg.UpdatesClass) string {
	var chats []tg.ChatClass
	switch u := updates.(type) {
	case *tg.Updates:
		chats = u.Chats
	case *tg.UpdatesCombined:
		chats = u.Chats
	}
	for _, chat := range chats {
		switch c := chat.(type) {
		case *tg.Chat:
			return strconv.FormatInt(c.ID, 10)
		case *tg.Channel:
			return remoteIDForChannel(c.ID)
		}
	}
	return ""
}

// UpdateGroupInfo edita título y descripción del grupo/canal.
func (p *TelegramPlugin) UpdateGroupInfo(ctx context.Context, req *conduitv1.PluginUpdateGroupInfoRequest) (*conduitv1.PluginUpdateGroupInfoResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	peer := p.lookupPeer(strings.TrimSpace(req.GetRemoteChatId()))
	if peer == nil || (peer.kind != kindChannel && peer.kind != kindGroup) {
		return nil, status.Errorf(codes.NotFound, "grupo de Telegram desconocido: %s", req.GetRemoteChatId())
	}
	if strings.TrimSpace(req.GetAvatarPath()) != "" && !req.GetSetTitle() && !req.GetSetDescription() {
		return &conduitv1.PluginUpdateGroupInfoResponse{Success: false, ErrorMessage: "Telegram no admite cambiar el avatar desde este cliente"}, nil
	}
	if req.GetSetTitle() {
		title := strings.TrimSpace(req.GetTitle())
		if title == "" {
			return nil, status.Error(codes.InvalidArgument, "title no puede quedar vacío")
		}
		if peer.kind == kindChannel {
			channel, ok := inputChannelFor(peer)
			if !ok {
				return &conduitv1.PluginUpdateGroupInfoResponse{Success: false, ErrorMessage: "canal inválido"}, nil
			}
			if _, err := api.ChannelsEditTitle(ctx, &tg.ChannelsEditTitleRequest{Channel: channel, Title: title}); err != nil {
				return &conduitv1.PluginUpdateGroupInfoResponse{Success: false, ErrorMessage: fmt.Sprintf("error cambiando el título: %v", err)}, nil
			}
		} else {
			if _, err := api.MessagesEditChatTitle(ctx, &tg.MessagesEditChatTitleRequest{ChatID: peer.id, Title: title}); err != nil {
				return &conduitv1.PluginUpdateGroupInfoResponse{Success: false, ErrorMessage: fmt.Sprintf("error cambiando el título: %v", err)}, nil
			}
		}
	}
	if req.GetSetDescription() {
		if _, err := api.MessagesEditChatAbout(ctx, &tg.MessagesEditChatAboutRequest{Peer: peer.peer, About: strings.TrimSpace(req.GetDescription())}); err != nil {
			return &conduitv1.PluginUpdateGroupInfoResponse{Success: false, ErrorMessage: fmt.Sprintf("error cambiando la descripción: %v", err)}, nil
		}
	}
	p.emitGroupUpdated(ctx, strings.TrimSpace(req.GetRemoteChatId()))
	return &conduitv1.PluginUpdateGroupInfoResponse{Success: true}, nil
}

// ManageInviteLink obtiene, revoca o canjea un enlace de invitación.
func (p *TelegramPlugin) ManageInviteLink(ctx context.Context, req *conduitv1.PluginManageInviteLinkRequest) (*conduitv1.PluginManageInviteLinkResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.GetAction())) {
	case "join":
		hash := inviteHash(req.GetLink())
		if hash == "" {
			return &conduitv1.PluginManageInviteLinkResponse{Success: false, ErrorMessage: "enlace de invitación inválido"}, nil
		}
		if _, err := api.MessagesImportChatInvite(ctx, hash); err != nil {
			return &conduitv1.PluginManageInviteLinkResponse{Success: false, ErrorMessage: fmt.Sprintf("error uniéndose al grupo: %v", err)}, nil
		}
		return &conduitv1.PluginManageInviteLinkResponse{Success: true}, nil
	case "get", "revoke":
		peer := p.lookupPeer(strings.TrimSpace(req.GetRemoteChatId()))
		if peer == nil {
			return nil, status.Errorf(codes.NotFound, "grupo de Telegram desconocido: %s", req.GetRemoteChatId())
		}
		exported, err := api.MessagesExportChatInvite(ctx, &tg.MessagesExportChatInviteRequest{
			Peer:                  peer.peer,
			LegacyRevokePermanent: strings.EqualFold(req.GetAction(), "revoke"),
		})
		if err != nil {
			return &conduitv1.PluginManageInviteLinkResponse{Success: false, ErrorMessage: fmt.Sprintf("error gestionando el enlace: %v", err)}, nil
		}
		link := ""
		if inv, ok := exported.(*tg.ChatInviteExported); ok {
			link = inv.Link
		}
		return &conduitv1.PluginManageInviteLinkResponse{Success: true, Link: link}, nil
	default:
		return nil, status.Error(codes.InvalidArgument, `action debe ser "get", "revoke" o "join"`)
	}
}

func inviteHash(link string) string {
	link = strings.TrimSpace(link)
	for _, marker := range []string{"joinchat/", "t.me/+"} {
		if idx := strings.Index(link, marker); idx >= 0 {
			hash := link[idx+len(marker):]
			if cut := strings.IndexAny(hash, "?/"); cut >= 0 {
				hash = hash[:cut]
			}
			return strings.TrimSpace(hash)
		}
	}
	return strings.TrimPrefix(link, "+")
}

// ManageGroupMember aplica ban/unban/mute/unmute en supergrupos o canales.
func (p *TelegramPlugin) ManageGroupMember(ctx context.Context, req *conduitv1.PluginManageGroupMemberRequest) (*conduitv1.PluginManageGroupMemberResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	peer := p.lookupPeer(strings.TrimSpace(req.GetRemoteChatId()))
	if peer == nil || (peer.kind != kindChannel && peer.kind != kindGroup) {
		return nil, status.Errorf(codes.NotFound, "grupo de Telegram desconocido: %s", req.GetRemoteChatId())
	}
	target := p.lookupPeer(strings.TrimSpace(req.GetRemoteId()))
	if target == nil || target.kind != kindUser {
		return &conduitv1.PluginManageGroupMemberResponse{Success: false, ErrorMessage: "miembro de Telegram desconocido"}, nil
	}
	action := strings.ToLower(strings.TrimSpace(req.GetAction()))
	if peer.kind == kindGroup {
		switch action {
		case "ban":
			user := inputUserFor(target)
			_, err = api.MessagesDeleteChatUser(ctx, &tg.MessagesDeleteChatUserRequest{ChatID: peer.id, UserID: user})
		case "unban":
			user := inputUserFor(target)
			_, err = api.MessagesAddChatUser(ctx, &tg.MessagesAddChatUserRequest{ChatID: peer.id, UserID: user})
		default:
			return &conduitv1.PluginManageGroupMemberResponse{Success: false, ErrorMessage: "los grupos básicos de Telegram sólo admiten ban/unban"}, nil
		}
		if err != nil {
			return &conduitv1.PluginManageGroupMemberResponse{Success: false, ErrorMessage: fmt.Sprintf("error moderando el grupo: %v", err)}, nil
		}
		return &conduitv1.PluginManageGroupMemberResponse{Success: true}, nil
	}
	channel, ok := inputChannelFor(peer)
	if !ok {
		return &conduitv1.PluginManageGroupMemberResponse{Success: false, ErrorMessage: "canal inválido"}, nil
	}
	rights := tg.ChatBannedRights{}
	switch action {
	case "ban":
		rights.ViewMessages = true
	case "unban":
		rights = tg.ChatBannedRights{}
	case "mute":
		rights.SendMessages = true
		if d := req.GetDurationSeconds(); d > 0 {
			rights.UntilDate = int(time.Now().Add(time.Duration(d) * time.Second).Unix())
		}
	case "unmute":
		rights = tg.ChatBannedRights{}
	default:
		return nil, status.Error(codes.InvalidArgument, `action debe ser "ban", "unban", "mute" o "unmute"`)
	}
	if _, err := api.ChannelsEditBanned(ctx, &tg.ChannelsEditBannedRequest{Channel: channel, Participant: target.peer, BannedRights: rights}); err != nil {
		return &conduitv1.PluginManageGroupMemberResponse{Success: false, ErrorMessage: fmt.Sprintf("error moderando el canal: %v", err)}, nil
	}
	p.emitGroupUpdated(ctx, strings.TrimSpace(req.GetRemoteChatId()))
	return &conduitv1.PluginManageGroupMemberResponse{Success: true}, nil
}

// ManageForumTopics lista y modifica temas de un supergrupo foro.
func (p *TelegramPlugin) ManageForumTopics(ctx context.Context, req *conduitv1.PluginForumTopicsRequest) (*conduitv1.PluginForumTopicsResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	peer := p.lookupPeer(strings.TrimSpace(req.GetRemoteChatId()))
	if peer == nil || peer.kind != kindChannel {
		return nil, status.Errorf(codes.NotFound, "foro de Telegram desconocido: %s", req.GetRemoteChatId())
	}
	action := strings.ToLower(strings.TrimSpace(req.GetAction()))
	switch action {
	case "list":
		// sigue abajo
	case "create":
		title := strings.TrimSpace(req.GetTitle())
		if title == "" {
			return nil, status.Error(codes.InvalidArgument, "title es obligatorio")
		}
		if _, err := api.MessagesCreateForumTopic(ctx, &tg.MessagesCreateForumTopicRequest{Peer: peer.peer, Title: title, RandomID: rand.Int63()}); err != nil {
			return &conduitv1.PluginForumTopicsResponse{Success: false, ErrorMessage: fmt.Sprintf("error creando el tema: %v", err)}, nil
		}
	case "edit", "close", "reopen", "delete", "pin":
		topicID, convErr := strconv.Atoi(strings.TrimSpace(req.GetTopicId()))
		if convErr != nil || topicID <= 0 {
			return nil, status.Error(codes.InvalidArgument, "topic_id inválido")
		}
		switch action {
		case "edit", "close", "reopen":
			edit := &tg.MessagesEditForumTopicRequest{Peer: peer.peer, TopicID: topicID}
			if action == "edit" {
				if title := strings.TrimSpace(req.GetTitle()); title != "" {
					edit.SetTitle(title)
				}
			} else {
				edit.SetClosed(action == "close")
			}
			if _, err := api.MessagesEditForumTopic(ctx, edit); err != nil {
				return &conduitv1.PluginForumTopicsResponse{Success: false, ErrorMessage: fmt.Sprintf("error editando el tema: %v", err)}, nil
			}
		case "pin":
			if _, err := api.MessagesUpdatePinnedForumTopic(ctx, &tg.MessagesUpdatePinnedForumTopicRequest{Peer: peer.peer, TopicID: topicID, Pinned: !req.GetClosed()}); err != nil {
				return &conduitv1.PluginForumTopicsResponse{Success: false, ErrorMessage: fmt.Sprintf("error fijando el tema: %v", err)}, nil
			}
		case "delete":
			if _, err := api.MessagesDeleteTopicHistory(ctx, &tg.MessagesDeleteTopicHistoryRequest{Peer: peer.peer, TopMsgID: topicID}); err != nil {
				return &conduitv1.PluginForumTopicsResponse{Success: false, ErrorMessage: fmt.Sprintf("error eliminando el tema: %v", err)}, nil
			}
		}
	default:
		return nil, status.Error(codes.InvalidArgument, `action inválida para temas de foro`)
	}
	topicsResp, err := api.MessagesGetForumTopics(ctx, &tg.MessagesGetForumTopicsRequest{Peer: peer.peer, Limit: 100})
	if err != nil {
		return &conduitv1.PluginForumTopicsResponse{Success: true, Topics: nil}, nil
	}
	out := &conduitv1.PluginForumTopicsResponse{Success: true}
	for _, t := range topicsResp.Topics {
		switch ft := t.(type) {
		case *tg.ForumTopic:
			topic := &conduitv1.ForumTopic{
				Id:        strconv.Itoa(ft.ID),
				Title:     ft.Title,
				Closed:    ft.Closed,
				Pinned:    ft.Pinned,
				IconEmoji: strconv.FormatInt(ft.IconEmojiID, 10),
			}
			if ft.IconEmojiID == 0 {
				topic.IconEmoji = ""
			}
			out.Topics = append(out.Topics, topic)
		}
	}
	return out, nil
}

// GetPostComments lee los comentarios de una publicación de canal usando el grupo de discusión.
func (p *TelegramPlugin) GetPostComments(ctx context.Context, req *conduitv1.PluginPostCommentsRequest) (*conduitv1.PluginPostCommentsResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	peer := p.lookupPeer(strings.TrimSpace(req.GetRemoteChatId()))
	if peer == nil {
		return nil, status.Errorf(codes.NotFound, "canal de Telegram desconocido: %s", req.GetRemoteChatId())
	}
	msgID, convErr := strconv.Atoi(strings.TrimSpace(req.GetRemoteMessageId()))
	if convErr != nil {
		return &conduitv1.PluginPostCommentsResponse{Success: false, ErrorMessage: "id de mensaje inválido"}, nil
	}
	discussion, err := api.MessagesGetDiscussionMessage(ctx, &tg.MessagesGetDiscussionMessageRequest{Peer: peer.peer, MsgID: msgID})
	if err != nil || discussion == nil || len(discussion.Messages) == 0 {
		return &conduitv1.PluginPostCommentsResponse{Success: true}, nil
	}
	first, ok := discussion.Messages[0].(*tg.Message)
	if !ok {
		return &conduitv1.PluginPostCommentsResponse{Success: true}, nil
	}
	discussionPeer := p.lookupPeer(discussionPeerRemoteID(discussion, first))
	if discussionPeer == nil {
		return &conduitv1.PluginPostCommentsResponse{Success: true}, nil
	}
	limit := req.GetLimit()
	if limit <= 0 {
		limit = 50
	}
	replies, err := api.MessagesGetReplies(ctx, &tg.MessagesGetRepliesRequest{
		Peer:      discussionPeer.peer,
		MsgID:     first.ID,
		Limit:     int(limit),
		AddOffset: int(req.GetOffset()),
	})
	if err != nil {
		return &conduitv1.PluginPostCommentsResponse{Success: false, ErrorMessage: fmt.Sprintf("error leyendo comentarios: %v", err)}, nil
	}
	out := &conduitv1.PluginPostCommentsResponse{Success: true, DiscussionChatId: discussionPeer.remoteID}
	messages := messagesFromClass(replies)
	for _, m := range messages {
		if m.ID == first.ID {
			continue
		}
		out.Comments = append(out.Comments, &conduitv1.PluginComment{
			RemoteMessageId: strconv.Itoa(m.ID),
			RemoteSenderId:  peerIDString(m.PeerID),
			Body:            m.Message,
			SentAtUnix:      int64(m.Date),
		})
	}
	return out, nil
}

func discussionPeerRemoteID(d *tg.MessagesDiscussionMessage, first *tg.Message) string {
	if first != nil && first.PeerID != nil {
		switch pid := first.PeerID.(type) {
		case *tg.PeerChannel:
			return remoteIDForChannel(pid.ChannelID)
		case *tg.PeerChat:
			return strconv.FormatInt(pid.ChatID, 10)
		}
	}
	return ""
}

func peerIDString(peer tg.PeerClass) string {
	switch p := peer.(type) {
	case *tg.PeerUser:
		return strconv.FormatInt(p.UserID, 10)
	case *tg.PeerChannel:
		return remoteIDForChannel(p.ChannelID)
	case *tg.PeerChat:
		return strconv.FormatInt(p.ChatID, 10)
	}
	return ""
}

func messagesFromClass(c tg.MessagesMessagesClass) []*tg.Message {
	var msgs []tg.MessageClass
	more := false
	switch m := c.(type) {
	case *tg.MessagesMessages:
		msgs = m.Messages
	case *tg.MessagesMessagesSlice:
		msgs = m.Messages
		more = true
	case *tg.MessagesChannelMessages:
		msgs = m.Messages
		more = true
	}
	_ = more
	var out []*tg.Message
	for _, mc := range msgs {
		if msg, ok := mc.(*tg.Message); ok {
			out = append(out, msg)
		}
	}
	return out
}

// SendInteractiveMessage envía un mensaje con teclado inline.
func (p *TelegramPlugin) SendInteractiveMessage(ctx context.Context, req *conduitv1.PluginInteractiveRequest) (*conduitv1.PluginInteractiveResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	peer := p.lookupPeer(strings.TrimSpace(req.GetRemoteChatId()))
	if peer == nil {
		return nil, status.Errorf(codes.NotFound, "chat de Telegram desconocido: %s", req.GetRemoteChatId())
	}
	text := strings.TrimSpace(req.GetBody())
	if title := strings.TrimSpace(req.GetTitle()); title != "" {
		text = title + "\n" + text
	}
	var rows []tg.KeyboardInlineButtonRow
	if len(req.GetButtons()) > 0 {
		row := tg.KeyboardInlineButtonRow{}
		for _, b := range req.GetButtons() {
			row.Buttons = append(row.Buttons, tg.KeyboardInlineButton{
				Text: b.GetText(),
				Type: &tg.InlineButtonTypeCallback{Data: []byte("id:" + b.GetId())},
			})
		}
		rows = append(rows, row)
	}
	for _, sec := range req.GetSections() {
		for _, r := range sec.GetRows() {
			rows = append(rows, tg.KeyboardInlineButtonRow{Buttons: []tg.KeyboardInlineButton{{
				Text: r.GetTitle(),
				Type: &tg.InlineButtonTypeCallback{Data: []byte("id:" + r.GetId())},
			}}})
		}
	}
	randomID := rand.Int63()
	updates, err := api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
		Peer:        peer.peer,
		Message:     text,
		RandomID:    randomID,
		ReplyMarkup: &tg.ReplyInlineMarkup{Rows: rows},
	})
	if err != nil {
		return &conduitv1.PluginInteractiveResponse{Success: false, ErrorMessage: fmt.Sprintf("error enviando mensaje interactivo: %v", err)}, nil
	}
	remoteID := extractMessageID(updates)
	if remoteID == "" {
		remoteID = strconv.FormatInt(randomID, 10)
	}
	return &conduitv1.PluginInteractiveResponse{Success: true, RemoteMessageId: remoteID}, nil
}

// BlockContact bloquea o desbloquea un contacto de Telegram.
func (p *TelegramPlugin) BlockContact(ctx context.Context, req *conduitv1.PluginBlockContactRequest) (*conduitv1.PluginBlockContactResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	peer := p.lookupPeer(strings.TrimSpace(req.GetRemoteId()))
	if peer == nil || peer.kind != kindUser {
		return &conduitv1.PluginBlockContactResponse{Success: false, ErrorMessage: "contacto de Telegram desconocido"}, nil
	}
	if req.GetBlocked() {
		if _, err := api.ContactsBlock(ctx, &tg.ContactsBlockRequest{ID: peer.peer}); err != nil {
			return &conduitv1.PluginBlockContactResponse{Success: false, ErrorMessage: fmt.Sprintf("error bloqueando: %v", err)}, nil
		}
		return &conduitv1.PluginBlockContactResponse{Success: true}, nil
	}
	if _, err := api.ContactsUnblock(ctx, &tg.ContactsUnblockRequest{ID: peer.peer}); err != nil {
		return &conduitv1.PluginBlockContactResponse{Success: false, ErrorMessage: fmt.Sprintf("error desbloqueando: %v", err)}, nil
	}
	return &conduitv1.PluginBlockContactResponse{Success: true}, nil
}

// UpdateOwnProfile edita nombre y bio de la cuenta propia.
func (p *TelegramPlugin) UpdateOwnProfile(ctx context.Context, req *conduitv1.PluginUpdateOwnProfileRequest) (*conduitv1.PluginUpdateOwnProfileResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetAvatarPath()) != "" && !req.GetSetDisplayName() && !req.GetSetBio() {
		return &conduitv1.PluginUpdateOwnProfileResponse{Success: false, ErrorMessage: "Telegram no admite cambiar el avatar desde este cliente"}, nil
	}
	update := &tg.AccountUpdateProfileRequest{}
	first, last := splitDisplayName(strings.TrimSpace(req.GetDisplayName()))
	if req.GetSetDisplayName() {
		if first == "" {
			return &conduitv1.PluginUpdateOwnProfileResponse{Success: false, ErrorMessage: "el nombre no puede quedar vacío"}, nil
		}
		update.FirstName = first
		update.LastName = last
	}
	if req.GetSetBio() {
		update.About = strings.TrimSpace(req.GetBio())
	}
	if req.GetSetDisplayName() {
		update.SetFirstName(first)
	}
	if req.GetSetBio() {
		update.SetAbout(update.About)
	}
	if update.FirstName == "" && req.GetSetBio() {
		// La API exige first_name aunque sólo se cambie la bio: se conserva el actual.
		if self, selfErr := p.currentClient().Self(ctx); selfErr == nil && self != nil {
			update.FirstName = self.FirstName
			update.LastName = self.LastName
			update.SetFirstName(self.FirstName)
		}
	}
	if _, err := api.AccountUpdateProfile(ctx, update); err != nil {
		return &conduitv1.PluginUpdateOwnProfileResponse{Success: false, ErrorMessage: fmt.Sprintf("error actualizando el perfil: %v", err)}, nil
	}
	return &conduitv1.PluginUpdateOwnProfileResponse{Success: true}, nil
}

// SubmitAuthStep entrega el código o la contraseña 2FA al flujo de login interactivo.
func (p *TelegramPlugin) SubmitAuthStep(ctx context.Context, req *conduitv1.PluginSubmitAuthStepRequest) (*conduitv1.PluginSubmitAuthStepResponse, error) {
	stepID := strings.TrimSpace(req.GetStepId())
	value := strings.TrimSpace(req.GetValue())
	p.authMu.Lock()
	pending := p.pendingAuthStep
	ch := p.pendingAuthCh
	p.authMu.Unlock()
	if pending == "" {
		return &conduitv1.PluginSubmitAuthStepResponse{Success: false, ErrorMessage: "no hay un paso de autenticación pendiente"}, nil
	}
	if stepID != pending {
		return &conduitv1.PluginSubmitAuthStepResponse{Success: false, ErrorMessage: fmt.Sprintf("se esperaba el paso %q", pending)}, nil
	}
	if value == "" {
		return nil, status.Error(codes.InvalidArgument, "value es obligatorio")
	}
	if ch == nil {
		return &conduitv1.PluginSubmitAuthStepResponse{Success: false, ErrorMessage: "no hay un flujo interactivo activo"}, nil
	}
	select {
	case ch <- value:
		return &conduitv1.PluginSubmitAuthStepResponse{Success: true, Message: "Paso recibido"}, nil
	default:
		return &conduitv1.PluginSubmitAuthStepResponse{Success: false, ErrorMessage: "ya hay un valor esperando ser procesado"}, nil
	}
}

func (p *TelegramPlugin) setPendingAuthStep(stepID, kind, message string) error {
	p.authMu.Lock()
	p.pendingAuthStep = stepID
	p.authMu.Unlock()
	p.emit(&conduitv1.PluginEvent{
		EventType:       "auth.step_required",
		RemoteMessageId: "auth-" + stepID,
		AuthStepId:      stepID,
		AuthStepKind:    kind,
		AuthStepMessage: message,
		Body:            message,
		SentAtUnix:      time.Now().Unix(),
	})
	return nil
}

func (p *TelegramPlugin) clearPendingAuthStep() {
	p.authMu.Lock()
	p.pendingAuthStep = ""
	p.authMu.Unlock()
}

// authenticatePhone completa el login con PHONE_CODE y, si hace falta, 2FA.
func (p *TelegramPlugin) authenticatePhone(ctx context.Context, client *telegram.Client, phone string) error {
	sent, err := client.API().AuthSendCode(ctx, &tg.AuthSendCodeRequest{
		PhoneNumber: phone,
		APIID:       p.apiID,
		APIHash:     p.apiHash,
	})
	if err != nil {
		return fmt.Errorf("enviando código: %w", err)
	}
	codeHash := ""
	if sc, ok := sent.(*tg.AuthSentCode); ok {
		codeHash = sc.PhoneCodeHash
	}
	if err := p.setPendingAuthStep("phone_code", "PHONE_CODE", "Ingresá el código enviado a "+phone); err != nil {
		return err
	}
	code, err := p.waitAuthStep(ctx, "phone_code")
	if err != nil {
		p.clearPendingAuthStep()
		return err
	}
	p.clearPendingAuthStep()
	if _, err := client.API().AuthSignIn(ctx, &tg.AuthSignInRequest{PhoneNumber: phone, PhoneCodeHash: codeHash, PhoneCode: code}); err != nil {
		if !tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
			return fmt.Errorf("código rechazado: %w", err)
		}
		if err := p.setPendingAuthStep("password", "PASSWORD", "Ingresá tu contraseña de nube (2FA)"); err != nil {
			return err
		}
		password, err := p.waitAuthStep(ctx, "password")
		if err != nil {
			p.clearPendingAuthStep()
			return err
		}
		p.clearPendingAuthStep()
		if _, err := client.Auth().Password(ctx, password); err != nil {
			return fmt.Errorf("contraseña 2FA rechazada: %w", err)
		}
	}
	return nil
}

func (p *TelegramPlugin) waitAuthStep(ctx context.Context, stepID string) (string, error) {
	p.authMu.Lock()
	ch := p.pendingAuthCh
	p.authMu.Unlock()
	if ch == nil {
		return "", fmt.Errorf("flujo de autenticación sin canal")
	}
	select {
	case value := <-ch:
		return value, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(5 * time.Minute):
		return "", fmt.Errorf("tiempo agotado esperando el paso %s", stepID)
	}
}

func (p *TelegramPlugin) emitGroupUpdated(ctx context.Context, chatID string) {
	info, err := p.GetGroupInfo(ctx, &conduitv1.PluginGetGroupInfoRequest{ChatId: chatID})
	if err != nil || info == nil {
		return
	}
	p.emit(&conduitv1.PluginEvent{
		EventType:       "group.updated",
		RemoteMessageId: "group-" + chatID,
		ChatJid:         chatID,
		Body:            info.GetTitle(),
		SentAtUnix:      time.Now().Unix(),
		GroupSnapshot:   info,
	})
}

func splitDisplayName(name string) (string, string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ""
	}
	if idx := strings.IndexAny(name, " "); idx > 0 {
		return strings.TrimSpace(name[:idx]), strings.TrimSpace(name[idx+1:])
	}
	return name, ""
}
