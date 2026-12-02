package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gotd/td/tg"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeGroupAdminAPI registra cada mutación MTProto y devuelve el error configurado.
type fakeGroupAdminAPI struct {
	inviteReq        *tg.ChannelsInviteToChannelRequest
	editBannedReq    *tg.ChannelsEditBannedRequest
	editAdminReq     *tg.ChannelsEditAdminRequest
	leaveChannel     tg.InputChannelClass
	addChatReq       *tg.MessagesAddChatUserRequest
	deleteChatReq    *tg.MessagesDeleteChatUserRequest
	editChatAdminReq *tg.MessagesEditChatAdminRequest
	err              error
}

func (f *fakeGroupAdminAPI) ChannelsInviteToChannel(_ context.Context, req *tg.ChannelsInviteToChannelRequest) (*tg.MessagesInvitedUsers, error) {
	f.inviteReq = req
	return &tg.MessagesInvitedUsers{}, f.err
}

func (f *fakeGroupAdminAPI) ChannelsEditBanned(_ context.Context, req *tg.ChannelsEditBannedRequest) (tg.UpdatesClass, error) {
	f.editBannedReq = req
	return &tg.Updates{}, f.err
}

func (f *fakeGroupAdminAPI) ChannelsEditAdmin(_ context.Context, req *tg.ChannelsEditAdminRequest) (tg.UpdatesClass, error) {
	f.editAdminReq = req
	return &tg.Updates{}, f.err
}

func (f *fakeGroupAdminAPI) ChannelsLeaveChannel(_ context.Context, channel tg.InputChannelClass) (tg.UpdatesClass, error) {
	f.leaveChannel = channel
	return &tg.Updates{}, f.err
}

func (f *fakeGroupAdminAPI) MessagesAddChatUser(_ context.Context, req *tg.MessagesAddChatUserRequest) (*tg.MessagesInvitedUsers, error) {
	f.addChatReq = req
	return &tg.MessagesInvitedUsers{}, f.err
}

func (f *fakeGroupAdminAPI) MessagesDeleteChatUser(_ context.Context, req *tg.MessagesDeleteChatUserRequest) (tg.UpdatesClass, error) {
	f.deleteChatReq = req
	return &tg.Updates{}, f.err
}

func (f *fakeGroupAdminAPI) MessagesEditChatAdmin(_ context.Context, req *tg.MessagesEditChatAdminRequest) (bool, error) {
	f.editChatAdminReq = req
	return true, f.err
}

func withChannelPeer(t *testing.T) *TelegramPlugin {
	t.Helper()
	p := NewTelegramPlugin()
	p.rememberPeer(&peerInfo{
		remoteID: "c100",
		kind:     kindChannel,
		id:       100,
		title:    "Equipo",
		peer:     &tg.InputPeerChannel{ChannelID: 100, AccessHash: 900},
	})
	p.rememberPeer(&peerInfo{
		remoteID: "u5",
		kind:     kindUser,
		id:       5,
		title:    "Grace",
		peer:     &tg.InputPeerUser{UserID: 5, AccessHash: 50},
	})
	return p
}

func withBasicGroupPeer(t *testing.T) *TelegramPlugin {
	t.Helper()
	p := NewTelegramPlugin()
	p.rememberPeer(&peerInfo{
		remoteID: "g200",
		kind:     kindGroup,
		id:       200,
		title:    "Amigos",
		peer:     &tg.InputPeerChat{ChatID: 200},
	})
	p.rememberPeer(&peerInfo{
		remoteID: "u5",
		kind:     kindUser,
		id:       5,
		title:    "Grace",
		peer:     &tg.InputPeerUser{UserID: 5, AccessHash: 50},
	})
	return p
}

func snapshotStub(calls *int) func(context.Context, string) (*conduitv1.PluginGroupInfoResponse, error) {
	return func(context.Context, string) (*conduitv1.PluginGroupInfoResponse, error) {
		*calls++
		return &conduitv1.PluginGroupInfoResponse{
			Title:       "Equipo",
			Description: "Grupo después de la mutación",
			Participants: []*conduitv1.PluginGroupParticipant{
				{RemoteId: "u5", Role: "member"},
			},
			SelfRole: "admin",
		}, nil
	}
}

func TestGroupAdminChannelOperations(t *testing.T) {
	cases := []struct {
		name   string
		op     conduitv1.GroupAdminOp
		verify func(t *testing.T, api *fakeGroupAdminAPI)
	}{
		{
			name: "add invita al canal",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_ADD,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.inviteReq
				if req == nil {
					t.Fatal("no se llamó a channels.inviteToChannel")
				}
				channel, ok := req.Channel.(*tg.InputChannel)
				if !ok || channel.ChannelID != 100 || channel.AccessHash != 900 {
					t.Fatalf("canal inesperado: %+v", req.Channel)
				}
				if len(req.Users) != 1 {
					t.Fatalf("se esperaba un usuario, obtenidos %d", len(req.Users))
				}
				user, ok := req.Users[0].(*tg.InputUser)
				if !ok || user.UserID != 5 || user.AccessHash != 50 {
					t.Fatalf("usuario inesperado: %+v", req.Users[0])
				}
			},
		},
		{
			name: "remove expulsa del canal",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_REMOVE,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.editBannedReq
				if req == nil {
					t.Fatal("no se llamó a channels.editBanned")
				}
				channel, ok := req.Channel.(*tg.InputChannel)
				if !ok || channel.ChannelID != 100 {
					t.Fatalf("canal inesperado: %+v", req.Channel)
				}
				participant, ok := req.Participant.(*tg.InputPeerUser)
				if !ok || participant.UserID != 5 {
					t.Fatalf("participante inesperado: %+v", req.Participant)
				}
				if !req.BannedRights.ViewMessages {
					t.Fatalf("la expulsión debía impedir ver mensajes: %+v", req.BannedRights)
				}
			},
		},
		{
			name: "promote da derechos de admin",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_PROMOTE,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.editAdminReq
				if req == nil {
					t.Fatal("no se llamó a channels.editAdmin")
				}
				user, ok := req.UserID.(*tg.InputUser)
				if !ok || user.UserID != 5 {
					t.Fatalf("usuario inesperado: %+v", req.UserID)
				}
				if req.AdminRights != promotedAdminRights() {
					t.Fatalf("derechos de admin inesperados: %+v", req.AdminRights)
				}
			},
		},
		{
			name: "demote quita derechos de admin",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_DEMOTE,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.editAdminReq
				if req == nil {
					t.Fatal("no se llamó a channels.editAdmin")
				}
				if req.AdminRights != (tg.ChatAdminRights{}) {
					t.Fatalf("al degradar los derechos debían quedar vacíos: %+v", req.AdminRights)
				}
			},
		},
		{
			name: "leave sale del canal",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				channel, ok := api.leaveChannel.(*tg.InputChannel)
				if !ok || channel.ChannelID != 100 || channel.AccessHash != 900 {
					t.Fatalf("canal inesperado al salir: %+v", api.leaveChannel)
				}
				if api.inviteReq != nil || api.editBannedReq != nil || api.editAdminReq != nil {
					t.Fatal("leave no debía disparar otra mutación")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := withChannelPeer(t)
			api := &fakeGroupAdminAPI{}
			snapshotCalls := 0
			resp, err := p.groupAdminWithAPI(context.Background(), api, &conduitv1.PluginGroupAdminRequest{
				ChatId:   "c100",
				Op:       tc.op,
				RemoteId: "u5",
			}, snapshotStub(&snapshotCalls))
			if err != nil {
				t.Fatalf("GroupAdmin devolvió error: %v", err)
			}
			if !resp.GetSuccess() {
				t.Fatalf("se esperaba éxito, obtenido %+v", resp)
			}
			tc.verify(t, api)

			if tc.op == conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE {
				if snapshotCalls != 0 {
					t.Fatalf("leave no debía refrescar el snapshot, llamadas=%d", snapshotCalls)
				}
				if len(resp.GetParticipants()) != 0 || resp.GetSelfRole() != "" {
					t.Fatalf("el grupo abandonado debía quedar vacío: %+v", resp)
				}
				return
			}

			if snapshotCalls != 1 {
				t.Fatalf("se esperaba un refresco de GetGroupInfo, obtenidos %d", snapshotCalls)
			}
			if resp.GetTitle() != "Equipo" || resp.GetSelfRole() != "admin" || len(resp.GetParticipants()) != 1 {
				t.Fatalf("el snapshot no se copió a la respuesta: %+v", resp)
			}
		})
	}
}

func TestGroupAdminBasicGroupOperations(t *testing.T) {
	cases := []struct {
		name   string
		op     conduitv1.GroupAdminOp
		verify func(t *testing.T, api *fakeGroupAdminAPI)
	}{
		{
			name: "add usa messages.addChatUser",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_ADD,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.addChatReq
				if req == nil || req.ChatID != 200 {
					t.Fatalf("mensajes.addChatUser inesperado: %+v", req)
				}
				user, ok := req.UserID.(*tg.InputUser)
				if !ok || user.UserID != 5 {
					t.Fatalf("usuario inesperado: %+v", req.UserID)
				}
			},
		},
		{
			name: "remove usa messages.deleteChatUser",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_REMOVE,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.deleteChatReq
				if req == nil || req.ChatID != 200 {
					t.Fatalf("messages.deleteChatUser inesperado: %+v", req)
				}
				user, ok := req.UserID.(*tg.InputUser)
				if !ok || user.UserID != 5 {
					t.Fatalf("usuario inesperado: %+v", req.UserID)
				}
			},
		},
		{
			name: "promote usa messages.editChatAdmin",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_PROMOTE,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.editChatAdminReq
				if req == nil || req.ChatID != 200 || !req.IsAdmin {
					t.Fatalf("messages.editChatAdmin inesperado: %+v", req)
				}
			},
		},
		{
			name: "demote usa messages.editChatAdmin",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_DEMOTE,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.editChatAdminReq
				if req == nil || req.ChatID != 200 || req.IsAdmin {
					t.Fatalf("messages.editChatAdmin inesperado: %+v", req)
				}
			},
		},
		{
			name: "leave usa messages.deleteChatUser con el usuario propio",
			op:   conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE,
			verify: func(t *testing.T, api *fakeGroupAdminAPI) {
				req := api.deleteChatReq
				if req == nil || req.ChatID != 200 {
					t.Fatalf("messages.deleteChatUser inesperado: %+v", req)
				}
				if _, ok := req.UserID.(*tg.InputUserSelf); !ok {
					t.Fatalf("leave debía usar InputUserSelf: %+v", req.UserID)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := withBasicGroupPeer(t)
			api := &fakeGroupAdminAPI{}
			snapshotCalls := 0
			resp, err := p.groupAdminWithAPI(context.Background(), api, &conduitv1.PluginGroupAdminRequest{
				ChatId:   "g200",
				Op:       tc.op,
				RemoteId: "u5",
			}, snapshotStub(&snapshotCalls))
			if err != nil {
				t.Fatalf("GroupAdmin devolvió error: %v", err)
			}
			if !resp.GetSuccess() {
				t.Fatalf("se esperaba éxito, obtenido %+v", resp)
			}
			tc.verify(t, api)
			if api.inviteReq != nil || api.editBannedReq != nil || api.editAdminReq != nil || api.leaveChannel != nil {
				t.Fatal("un grupo básico no debía usar los métodos de canal")
			}
		})
	}
}

func TestGroupAdminProviderRejectionReturnsReasonWithoutSnapshot(t *testing.T) {
	for _, op := range []conduitv1.GroupAdminOp{
		conduitv1.GroupAdminOp_GROUP_ADMIN_OP_ADD,
		conduitv1.GroupAdminOp_GROUP_ADMIN_OP_REMOVE,
		conduitv1.GroupAdminOp_GROUP_ADMIN_OP_PROMOTE,
		conduitv1.GroupAdminOp_GROUP_ADMIN_OP_DEMOTE,
		conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE,
	} {
		t.Run(op.String(), func(t *testing.T) {
			p := withChannelPeer(t)
			api := &fakeGroupAdminAPI{err: errors.New("CHAT_ADMIN_REQUIRED")}
			snapshotCalls := 0
			resp, err := p.groupAdminWithAPI(context.Background(), api, &conduitv1.PluginGroupAdminRequest{
				ChatId:   "c100",
				Op:       op,
				RemoteId: "u5",
			}, snapshotStub(&snapshotCalls))
			if err != nil {
				t.Fatalf("un rechazo del proveedor no debía ser error gRPC: %v", err)
			}
			if resp.GetSuccess() {
				t.Fatalf("se esperaba success=false: %+v", resp)
			}
			if !strings.Contains(resp.GetErrorMessage(), "CHAT_ADMIN_REQUIRED") {
				t.Fatalf("el motivo no se muestra: %q", resp.GetErrorMessage())
			}
			if snapshotCalls != 0 {
				t.Fatalf("un rechazo no debía refrescar el snapshot, llamadas=%d", snapshotCalls)
			}
		})
	}
}

func TestGroupAdminRefreshFailureIsGRPCError(t *testing.T) {
	p := withChannelPeer(t)
	api := &fakeGroupAdminAPI{}
	_, err := p.groupAdminWithAPI(context.Background(), api, &conduitv1.PluginGroupAdminRequest{
		ChatId:   "c100",
		Op:       conduitv1.GroupAdminOp_GROUP_ADMIN_OP_ADD,
		RemoteId: "u5",
	}, func(context.Context, string) (*conduitv1.PluginGroupInfoResponse, error) {
		return nil, status.Error(codes.Unavailable, "lectura falló")
	})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("se esperaba Unavailable al fallar el refresco, obtenido %v", err)
	}
}

func TestManifestDeclaresGroupAdminAndDirectoryCapabilities(t *testing.T) {
	manifest, err := NewTelegramPlugin().GetManifest(context.Background(), &conduitv1.GetManifestRequest{})
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}

	declared := make(map[string]bool, len(manifest.GetCapabilities()))
	for _, capability := range manifest.GetCapabilities() {
		declared[capability] = true
	}
	for _, want := range []string{"group_admin", "contact_directory"} {
		if !declared[want] {
			t.Fatalf("el manifest no declara %s: %v", want, manifest.GetCapabilities())
		}
	}
}

func TestGroupAdminGuards(t *testing.T) {
	t.Run("sin cliente conectado", func(t *testing.T) {
		_, err := NewTelegramPlugin().GroupAdmin(context.Background(), &conduitv1.PluginGroupAdminRequest{
			ChatId: "c100",
			Op:     conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE,
		})
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("se esperaba FailedPrecondition, obtenido %v", err)
		}
	})

	t.Run("chat_id vacío", func(t *testing.T) {
		_, err := withClient(t).GroupAdmin(context.Background(), &conduitv1.PluginGroupAdminRequest{
			Op: conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE,
		})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("se esperaba InvalidArgument, obtenido %v", err)
		}
	})

	t.Run("peer desconocido", func(t *testing.T) {
		_, err := withClient(t).GroupAdmin(context.Background(), &conduitv1.PluginGroupAdminRequest{
			ChatId: "g404",
			Op:     conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE,
		})
		if status.Code(err) != codes.NotFound {
			t.Fatalf("se esperaba NotFound, obtenido %v", err)
		}
	})

	t.Run("operación desconocida", func(t *testing.T) {
		p := withChannelPeer(t)
		_, err := p.groupAdminWithAPI(context.Background(), &fakeGroupAdminAPI{}, &conduitv1.PluginGroupAdminRequest{
			ChatId:   "c100",
			Op:       conduitv1.GroupAdminOp_GROUP_ADMIN_OP_UNSPECIFIED,
			RemoteId: "u5",
		}, snapshotStub(new(int)))
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("se esperaba InvalidArgument, obtenido %v", err)
		}
	})

	t.Run("target faltante", func(t *testing.T) {
		p := withChannelPeer(t)
		_, err := p.groupAdminWithAPI(context.Background(), &fakeGroupAdminAPI{}, &conduitv1.PluginGroupAdminRequest{
			ChatId: "c100",
			Op:     conduitv1.GroupAdminOp_GROUP_ADMIN_OP_ADD,
		}, snapshotStub(new(int)))
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("se esperaba InvalidArgument, obtenido %v", err)
		}
	})

	t.Run("target desconocido", func(t *testing.T) {
		p := withChannelPeer(t)
		_, err := p.groupAdminWithAPI(context.Background(), &fakeGroupAdminAPI{}, &conduitv1.PluginGroupAdminRequest{
			ChatId:   "c100",
			Op:       conduitv1.GroupAdminOp_GROUP_ADMIN_OP_ADD,
			RemoteId: "u404",
		}, snapshotStub(new(int)))
		if status.Code(err) != codes.NotFound {
			t.Fatalf("se esperaba NotFound, obtenido %v", err)
		}
	})

	t.Run("chat que no es grupo", func(t *testing.T) {
		p := withChannelPeer(t)
		_, err := p.groupAdminWithAPI(context.Background(), &fakeGroupAdminAPI{}, &conduitv1.PluginGroupAdminRequest{
			ChatId:   "u5",
			Op:       conduitv1.GroupAdminOp_GROUP_ADMIN_OP_LEAVE,
			RemoteId: "u5",
		}, snapshotStub(new(int)))
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("se esperaba InvalidArgument, obtenido %v", err)
		}
	})
}
