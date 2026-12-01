package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/gotd/td/tg"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// groupAdminAPI es la parte de la API de Telegram que usan las mutaciones de
// grupo. *tg.Client la satisface; los tests inyectan un doble.
type groupAdminAPI interface {
	ChannelsInviteToChannel(ctx context.Context, request *tg.ChannelsInviteToChannelRequest) (*tg.MessagesInvitedUsers, error)
	ChannelsEditBanned(ctx context.Context, request *tg.ChannelsEditBannedRequest) (tg.UpdatesClass, error)
	ChannelsEditAdmin(ctx context.Context, request *tg.ChannelsEditAdminRequest) (tg.UpdatesClass, error)
	ChannelsLeaveChannel(ctx context.Context, channel tg.InputChannelClass) (tg.UpdatesClass, error)
	MessagesAddChatUser(ctx context.Context, request *tg.MessagesAddChatUserRequest) (*tg.MessagesInvitedUsers, error)
	MessagesDeleteChatUser(ctx context.Context, request *tg.MessagesDeleteChatUserRequest) (tg.UpdatesClass, error)
	MessagesEditChatAdmin(ctx context.Context, request *tg.MessagesEditChatAdminRequest) (bool, error)
}

// GroupAdmin aplica una mutación de miembros y devuelve el snapshot refrescado
// por GetGroupInfo. Un rechazo del proveedor se informa en la respuesta, no como
// error gRPC, para que el core conserve el snapshot anterior y muestre el motivo.
func (p *TelegramPlugin) GroupAdmin(ctx context.Context, req *conduitv1.PluginGroupAdminRequest) (*conduitv1.PluginGroupAdminResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.FailedPrecondition, "el plugin de Telegram no está conectado")
	}

	return p.groupAdminWithAPI(ctx, client.API(), req, func(ctx context.Context, chatID string) (*conduitv1.PluginGroupInfoResponse, error) {
		return p.GetGroupInfo(ctx, &conduitv1.PluginGetGroupInfoRequest{ChatId: chatID})
	})
}

// groupAdminWithAPI separa la mutación de la lectura del snapshot para poder
// probar los llamados MTProto sin abrir una sesión real.
func (p *TelegramPlugin) groupAdminWithAPI(
	ctx context.Context,
	api groupAdminAPI,
	req *conduitv1.PluginGroupAdminRequest,
	snapshot func(context.Context, string) (*conduitv1.PluginGroupInfoResponse, error),
) (*conduitv1.PluginGroupAdminResponse, error) {
	chatID := strings.TrimSpace(req.GetChatId())
	if chatID == "" {
		return nil, status.Error(codes.InvalidArgument, "chat_id es obligatorio")
	}

	peer := p.lookupPeer(chatID)
	if peer == nil {
		return nil, status.Errorf(codes.NotFound, "chat de Telegram desconocido: %s", chatID)
	}
	if peer.kind != kindChannel && peer.kind != kindGroup {
		return nil, status.Errorf(codes.InvalidArgument, "chat_id %q no es un grupo", chatID)
	}

	op := req.GetOp()
	if op == conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE {
		if err := leaveGroup(ctx, api, peer); err != nil {
			return groupAdminFailure("error saliendo del grupo de Telegram", err), nil
		}
		// La cuenta ya no pertenece al grupo: el snapshot queda vacío.
		return &conduitv1.PluginGroupAdminResponse{Success: true, Title: peer.title}, nil
	}

	target, err := p.groupAdminTarget(req.GetRemoteId())
	if err != nil {
		return nil, err
	}

	switch op {
	case conduitv1.GroupAdminOp_GROUP_ADMIN_OP_ADD:
		err = addGroupMember(ctx, api, peer, target)
	case conduitv1.GroupAdminOp_GROUP_ADMIN_OP_REMOVE:
		err = removeGroupMember(ctx, api, peer, target)
	case conduitv1.GroupAdminOp_GROUP_ADMIN_OP_PROMOTE:
		err = setGroupAdmin(ctx, api, peer, target, true)
	case conduitv1.GroupAdminOp_GROUP_ADMIN_OP_DEMOTE:
		err = setGroupAdmin(ctx, api, peer, target, false)
	default:
		return nil, status.Errorf(codes.InvalidArgument, "operación de grupo desconocida: %s", op)
	}
	if err != nil {
		return groupAdminFailure(groupAdminAction(op), err), nil
	}

	info, err := snapshot(ctx, chatID)
	if err != nil {
		return nil, err
	}
	return groupAdminSnapshot(info), nil
}

// groupAdminTarget resuelve el miembro objetivo desde la caché local de contactos.
func (p *TelegramPlugin) groupAdminTarget(remoteID string) (*peerInfo, error) {
	remoteID = strings.TrimSpace(remoteID)
	if remoteID == "" {
		return nil, status.Error(codes.InvalidArgument, "remote_id es obligatorio para esta operación")
	}
	target := p.lookupPeer(remoteID)
	if target == nil {
		return nil, status.Errorf(codes.NotFound, "contacto de Telegram desconocido: %s", remoteID)
	}
	if target.kind != kindUser {
		return nil, status.Errorf(codes.InvalidArgument, "remote_id %q no es un usuario", remoteID)
	}
	return target, nil
}

// addGroupMember invita al usuario al canal o lo agrega a un grupo básico.
func addGroupMember(ctx context.Context, api groupAdminAPI, peer, target *peerInfo) error {
	user := inputUserFor(target)
	if user == nil {
		return fmt.Errorf("usuario de Telegram inválido: %s", target.remoteID)
	}
	if peer.kind == kindGroup {
		_, err := api.MessagesAddChatUser(ctx, &tg.MessagesAddChatUserRequest{
			ChatID: peer.id,
			UserID: user,
		})
		return err
	}

	channel, ok := inputChannelFor(peer)
	if !ok {
		return fmt.Errorf("canal de Telegram inválido: %s", peer.remoteID)
	}
	_, err := api.ChannelsInviteToChannel(ctx, &tg.ChannelsInviteToChannelRequest{
		Channel: channel,
		Users:   []tg.InputUserClass{user},
	})
	return err
}

// removeGroupMember expulsa al usuario del canal o del grupo básico.
func removeGroupMember(ctx context.Context, api groupAdminAPI, peer, target *peerInfo) error {
	user := inputUserFor(target)
	if user == nil {
		return fmt.Errorf("usuario de Telegram inválido: %s", target.remoteID)
	}
	if peer.kind == kindGroup {
		_, err := api.MessagesDeleteChatUser(ctx, &tg.MessagesDeleteChatUserRequest{
			ChatID: peer.id,
			UserID: user,
		})
		return err
	}

	channel, ok := inputChannelFor(peer)
	if !ok {
		return fmt.Errorf("canal de Telegram inválido: %s", peer.remoteID)
	}
	_, err := api.ChannelsEditBanned(ctx, &tg.ChannelsEditBannedRequest{
		Channel:     channel,
		Participant: target.peer,
		BannedRights: tg.ChatBannedRights{
			ViewMessages: true,
		},
	})
	return err
}

// setGroupAdmin promueve o degrada al usuario. Un canal recibe los derechos de
// admin del plugin; al degradar se envían derechos vacíos.
func setGroupAdmin(ctx context.Context, api groupAdminAPI, peer, target *peerInfo, promote bool) error {
	user := inputUserFor(target)
	if user == nil {
		return fmt.Errorf("usuario de Telegram inválido: %s", target.remoteID)
	}
	if peer.kind == kindGroup {
		_, err := api.MessagesEditChatAdmin(ctx, &tg.MessagesEditChatAdminRequest{
			ChatID:  peer.id,
			UserID:  user,
			IsAdmin: promote,
		})
		return err
	}

	channel, ok := inputChannelFor(peer)
	if !ok {
		return fmt.Errorf("canal de Telegram inválido: %s", peer.remoteID)
	}
	rights := tg.ChatAdminRights{}
	if promote {
		rights = promotedAdminRights()
	}
	_, err := api.ChannelsEditAdmin(ctx, &tg.ChannelsEditAdminRequest{
		Channel:     channel,
		UserID:      user,
		AdminRights: rights,
	})
	return err
}

// leaveGroup saca a la cuenta propia del canal o del grupo básico.
func leaveGroup(ctx context.Context, api groupAdminAPI, peer *peerInfo) error {
	if peer.kind == kindGroup {
		_, err := api.MessagesDeleteChatUser(ctx, &tg.MessagesDeleteChatUserRequest{
			ChatID: peer.id,
			UserID: &tg.InputUserSelf{},
		})
		return err
	}

	channel, ok := inputChannelFor(peer)
	if !ok {
		return fmt.Errorf("canal de Telegram inválido: %s", peer.remoteID)
	}
	_, err := api.ChannelsLeaveChannel(ctx, channel)
	return err
}

// promotedAdminRights define los permisos que el plugin otorga al promover.
func promotedAdminRights() tg.ChatAdminRights {
	return tg.ChatAdminRights{
		ChangeInfo:     true,
		DeleteMessages: true,
		BanUsers:       true,
		InviteUsers:    true,
		PinMessages:    true,
		ManageTopics:   true,
	}
}

// inputChannelFor convierte el peer cacheado de un canal en InputChannel.
func inputChannelFor(peer *peerInfo) (tg.InputChannelClass, bool) {
	inputPeer, ok := peer.peer.(*tg.InputPeerChannel)
	if !ok || inputPeer == nil {
		return nil, false
	}
	return &tg.InputChannel{ChannelID: inputPeer.ChannelID, AccessHash: inputPeer.AccessHash}, true
}

// inputUserFor convierte el peer cacheado de un usuario en InputUser.
func inputUserFor(peer *peerInfo) tg.InputUserClass {
	switch inputPeer := peer.peer.(type) {
	case *tg.InputPeerUser:
		if inputPeer == nil {
			return nil
		}
		return &tg.InputUser{UserID: inputPeer.UserID, AccessHash: inputPeer.AccessHash}
	case *tg.InputPeerSelf:
		return &tg.InputUserSelf{}
	}
	return nil
}

// groupAdminAction describe la operación rechazada en el mensaje de error.
func groupAdminAction(op conduitv1.GroupAdminOp) string {
	switch op {
	case conduitv1.GroupAdminOp_GROUP_ADMIN_OP_ADD:
		return "error agregando al grupo de Telegram"
	case conduitv1.GroupAdminOp_GROUP_ADMIN_OP_REMOVE:
		return "error quitando del grupo de Telegram"
	case conduitv1.GroupAdminOp_GROUP_ADMIN_OP_PROMOTE:
		return "error promoviendo a admin en Telegram"
	case conduitv1.GroupAdminOp_GROUP_ADMIN_OP_DEMOTE:
		return "error degradando a miembro en Telegram"
	default:
		return "error actualizando el grupo de Telegram"
	}
}

// groupAdminFailure envuelve un rechazo del proveedor en la respuesta.
func groupAdminFailure(action string, err error) *conduitv1.PluginGroupAdminResponse {
	return &conduitv1.PluginGroupAdminResponse{
		Success:      false,
		ErrorMessage: fmt.Sprintf("%s: %v", action, err),
	}
}

// groupAdminSnapshot copia el snapshot de GetGroupInfo al contrato de la mutación.
func groupAdminSnapshot(info *conduitv1.PluginGroupInfoResponse) *conduitv1.PluginGroupAdminResponse {
	if info == nil {
		return &conduitv1.PluginGroupAdminResponse{Success: true}
	}
	return &conduitv1.PluginGroupAdminResponse{
		Success:      true,
		Title:        info.GetTitle(),
		Description:  info.GetDescription(),
		AvatarUrl:    info.GetAvatarUrl(),
		Participants: info.GetParticipants(),
		SelfRole:     info.GetSelfRole(),
	}
}

// *tg.Client implementa la interfaz usada por las mutaciones de grupo.
var _ groupAdminAPI = (*tg.Client)(nil)
