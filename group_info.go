package main

import (
	"context"
	"strings"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// groupInfoPageLimit y groupInfoMaxPages acotan la lectura de miembros a 2000.
	groupInfoPageLimit = 200
	groupInfoMaxPages  = 10
)

// GetGroupInfo devuelve la información del panel de grupo: título, descripción,
// cantidad de miembros, la lista con sus roles y el rol propio. El core la persiste
// como snapshot, así que sólo se devuelve error cuando no hay nada que leer.
func (p *TelegramPlugin) GetGroupInfo(ctx context.Context, req *conduitv1.PluginGetGroupInfoRequest) (*conduitv1.PluginGroupInfoResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.FailedPrecondition, "el plugin de Telegram no está conectado")
	}

	chatID := strings.TrimSpace(req.GetChatId())
	if chatID == "" {
		return nil, status.Error(codes.InvalidArgument, "chat_id es obligatorio")
	}

	peer := p.lookupPeer(chatID)
	if peer == nil {
		return nil, status.Errorf(codes.NotFound, "chat de Telegram desconocido: %s", chatID)
	}

	switch peer.kind {
	case kindChannel:
		return p.channelGroupInfo(ctx, client, peer)
	case kindGroup:
		return p.chatGroupInfo(ctx, client, peer)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "chat_id %q no es un grupo", chatID)
	}
}

// channelGroupInfo lee un supergrupo/canal: primero la ficha completa y después los
// participantes pagina a pagina, sin pasar del tope para no bloquear el RPC.
func (p *TelegramPlugin) channelGroupInfo(ctx context.Context, client *telegram.Client, peer *peerInfo) (*conduitv1.PluginGroupInfoResponse, error) {
	inputPeer, ok := peer.peer.(*tg.InputPeerChannel)
	if !ok || inputPeer == nil {
		return nil, status.Errorf(codes.InvalidArgument, "canal de Telegram inválido: %s", peer.remoteID)
	}
	channel := &tg.InputChannel{ChannelID: inputPeer.ChannelID, AccessHash: inputPeer.AccessHash}
	api := client.API()

	full, err := api.ChannelsGetFullChannel(ctx, channel)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "channels.getFullChannel falló: %v", err)
	}
	title, about := channelFullInfo(full, peer.title)

	var participants []tg.ChannelParticipantClass
	var users []tg.UserClass
	for page := 0; page < groupInfoMaxPages; page++ {
		res, err := api.ChannelsGetParticipants(ctx, &tg.ChannelsGetParticipantsRequest{
			Channel: channel,
			Filter:  &tg.ChannelParticipantsRecent{},
			Offset:  page * groupInfoPageLimit,
			Limit:   groupInfoPageLimit,
		})
		if err != nil {
			return nil, status.Errorf(codes.Unavailable, "channels.getParticipants falló: %v", err)
		}
		list, ok := res.(*tg.ChannelsChannelParticipants)
		if !ok || list == nil {
			break // channels.channelParticipantsNotModified no aporta nada nuevo
		}
		participants = append(participants, list.Participants...)
		users = append(users, list.Users...)
		if len(list.Participants) < groupInfoPageLimit {
			break
		}
	}

	return buildChannelGroupInfo(title, about, participants, users), nil
}

// channelFullInfo extrae el título del canal y su descripción de la ficha completa.
func channelFullInfo(full *tg.MessagesChatFull, fallbackTitle string) (string, string) {
	title := fallbackTitle
	about := ""
	if full == nil {
		return title, about
	}
	for _, chatClass := range full.Chats {
		if chat, ok := chatClass.(*tg.Channel); ok && chat != nil && chat.Title != "" {
			title = chat.Title
			break
		}
	}
	if channelFull, ok := full.FullChat.(*tg.ChannelFull); ok && channelFull != nil {
		about = channelFull.About
	}
	return title, about
}

// chatGroupInfo lee un grupo básico: ficha completa con título, descripción y miembros.
func (p *TelegramPlugin) chatGroupInfo(ctx context.Context, client *telegram.Client, peer *peerInfo) (*conduitv1.PluginGroupInfoResponse, error) {
	full, err := client.API().MessagesGetFullChat(ctx, peer.id)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "messages.getFullChat falló: %v", err)
	}

	title := peer.title
	about := ""
	var participants []tg.ChatParticipantClass
	var users []tg.UserClass
	if full != nil {
		users = full.Users
		for _, chatClass := range full.Chats {
			if chat, ok := chatClass.(*tg.Chat); ok && chat != nil && chat.Title != "" {
				title = chat.Title
				break
			}
		}
		if chatFull, ok := full.FullChat.(*tg.ChatFull); ok && chatFull != nil {
			about = chatFull.About
			// Un grupo sin lista visible (por ejemplo un foro) devuelve cero miembros.
			if list, ok := chatFull.Participants.(*tg.ChatParticipants); ok && list != nil {
				participants = list.Participants
			}
		}
	}

	return buildChatGroupInfo(title, about, participants, users), nil
}

// buildChannelGroupInfo traduce la respuesta de channels.getParticipants al contrato
// del panel, usando la misma convención remote_id ("u<id>") que SyncContacts.
func buildChannelGroupInfo(title, about string, participants []tg.ChannelParticipantClass, users []tg.UserClass) *conduitv1.PluginGroupInfoResponse {
	directory := userDirectory(users)
	members := make([]*conduitv1.PluginGroupParticipant, 0, len(participants))
	selfRole := "unknown"

	for _, participantClass := range participants {
		var userID int64
		role := "member"
		switch participant := participantClass.(type) {
		case *tg.ChannelParticipant:
			if participant == nil {
				continue
			}
			userID = participant.UserID
		case *tg.ChannelParticipantSelf:
			if participant == nil {
				continue
			}
			userID = participant.UserID
		case *tg.ChannelParticipantAdmin:
			if participant == nil {
				continue
			}
			userID = participant.UserID
			role = "admin"
		case *tg.ChannelParticipantCreator:
			if participant == nil {
				continue
			}
			userID = participant.UserID
			role = "owner"
		default:
			continue // ChannelParticipantBanned/Left: ya no forman parte del grupo
		}

		member, isSelf := groupParticipant(userID, role, directory)
		if isSelf {
			selfRole = role
		}
		members = append(members, member)
	}

	return groupInfoResponse(title, about, members, selfRole)
}

// buildChatGroupInfo traduce la lista de miembros de un grupo básico al contrato del panel.
func buildChatGroupInfo(title, about string, participants []tg.ChatParticipantClass, users []tg.UserClass) *conduitv1.PluginGroupInfoResponse {
	directory := userDirectory(users)
	members := make([]*conduitv1.PluginGroupParticipant, 0, len(participants))
	selfRole := "unknown"

	for _, participantClass := range participants {
		var userID int64
		role := "member"
		switch participant := participantClass.(type) {
		case *tg.ChatParticipant:
			if participant == nil {
				continue
			}
			userID = participant.UserID
		case *tg.ChatParticipantAdmin:
			if participant == nil {
				continue
			}
			userID = participant.UserID
			role = "admin"
		case *tg.ChatParticipantCreator:
			if participant == nil {
				continue
			}
			userID = participant.UserID
			role = "owner"
		default:
			continue
		}

		member, isSelf := groupParticipant(userID, role, directory)
		if isSelf {
			selfRole = role
		}
		members = append(members, member)
	}

	return groupInfoResponse(title, about, members, selfRole)
}

// userDirectory indexa los usuarios mencionados por ID para resolver nombre y cuenta propia.
func userDirectory(users []tg.UserClass) map[int64]*tg.User {
	directory := make(map[int64]*tg.User, len(users))
	for _, userClass := range users {
		if user, ok := userClass.(*tg.User); ok && user != nil {
			directory[user.ID] = user
		}
	}
	return directory
}

// groupParticipant arma un miembro del panel. Una cuenta borrada conserva id y rol
// aunque no haya registro de usuario: así el panel no pierde el cupo del miembro.
func groupParticipant(userID int64, role string, directory map[int64]*tg.User) (*conduitv1.PluginGroupParticipant, bool) {
	participant := &conduitv1.PluginGroupParticipant{
		RemoteId: userRemoteID(userID),
		Role:     role,
	}
	user := directory[userID]
	if user == nil {
		return participant, false
	}

	participant.DisplayName = userDisplayName(user)
	participant.Phone = userPhone(user.Phone)
	participant.Handle = user.Username
	participant.IsSelf = user.Self
	return participant, user.Self
}

// userDisplayName prefiere nombre y apellido; si no existen usa el usuario de Telegram.
func userDisplayName(user *tg.User) string {
	name := strings.TrimSpace(strings.TrimSpace(user.FirstName) + " " + strings.TrimSpace(user.LastName))
	if name == "" {
		name = user.Username
	}
	return name
}

// userPhone expone el teléfono con el prefijo + que muestra el panel.
func userPhone(phone string) string {
	phone = strings.TrimSpace(phone)
	if phone == "" || strings.HasPrefix(phone, "+") {
		return phone
	}
	return "+" + phone
}

// groupInfoResponse arma la respuesta con la cantidad real de miembros devueltos.
func groupInfoResponse(title, about string, members []*conduitv1.PluginGroupParticipant, selfRole string) *conduitv1.PluginGroupInfoResponse {
	return &conduitv1.PluginGroupInfoResponse{
		Title:        title,
		Description:  about,
		Participants: members,
		MemberCount:  int32(len(members)),
		SelfRole:     selfRole,
	}
}
