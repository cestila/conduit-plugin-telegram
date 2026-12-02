package main

import (
	"context"
	"testing"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// channelUsers builds the user directory returned by ChannelsGetParticipants.
func channelUsers() []tg.UserClass {
	return []tg.UserClass{
		&tg.User{ID: 1, FirstName: "Ana", LastName: "Dueña", Username: "ana", Phone: "5491100000001"},
		&tg.User{ID: 2, FirstName: "Beto", Username: "beto"},
		&tg.User{ID: 3, FirstName: "Caro", Phone: "5491100000003"},
		&tg.User{ID: 4, FirstName: "Yo", Username: "yo", Phone: "5491100000004", Self: true},
	}
}

func channelParticipants() []tg.ChannelParticipantClass {
	return []tg.ChannelParticipantClass{
		&tg.ChannelParticipantCreator{UserID: 1},
		&tg.ChannelParticipantAdmin{UserID: 2},
		&tg.ChannelParticipant{UserID: 3},
		&tg.ChannelParticipantSelf{UserID: 4},
		// Departed members are not part of the panel.
		&tg.ChannelParticipantBanned{Left: true, Peer: &tg.PeerUser{UserID: 3}},
		&tg.ChannelParticipantLeft{Peer: &tg.PeerUser{UserID: 2}},
		// Deleted account: participant without a user record keeps its id and role.
		&tg.ChannelParticipant{UserID: 99},
	}
}

func TestBuildChannelGroupInfoMapsMembers(t *testing.T) {
	resp := buildChannelGroupInfo("Familia", "Los sábados hay asado", channelParticipants(), channelUsers())

	if resp.GetTitle() != "Familia" {
		t.Fatalf("title inesperado: %q", resp.GetTitle())
	}
	if resp.GetDescription() != "Los sábados hay asado" {
		t.Fatalf("description inesperada: %q", resp.GetDescription())
	}
	if resp.GetAvatarUrl() != "" {
		t.Fatalf("avatar_url debía quedar vacío, obtenido %q", resp.GetAvatarUrl())
	}
	if got := len(resp.GetParticipants()); got != 5 {
		t.Fatalf("se esperaban 5 participantes vigentes, obtenidos %d: %+v", got, resp.GetParticipants())
	}
	if resp.GetMemberCount() != 5 {
		t.Fatalf("member_count debía contar los devueltos: %d", resp.GetMemberCount())
	}
	if resp.GetSelfRole() != "member" {
		t.Fatalf("self_role esperado member, obtenido %q", resp.GetSelfRole())
	}

	byRemote := map[string]*conduitv1.PluginGroupParticipant{}
	for _, participant := range resp.GetParticipants() {
		byRemote[participant.GetRemoteId()] = participant
	}

	owner := byRemote["u1"]
	if owner == nil || owner.GetRole() != "owner" {
		t.Fatalf("el creador debía mapear a owner: %+v", owner)
	}
	if owner.GetDisplayName() != "Ana Dueña" {
		t.Fatalf("display_name esperado Ana Dueña, obtenido %q", owner.GetDisplayName())
	}
	if owner.GetPhone() != "+5491100000001" {
		t.Fatalf("phone esperado +5491100000001, obtenido %q", owner.GetPhone())
	}
	if owner.GetHandle() != "ana" {
		t.Fatalf("handle esperado ana, obtenido %q", owner.GetHandle())
	}

	admin := byRemote["u2"]
	if admin == nil || admin.GetRole() != "admin" {
		t.Fatalf("el admin debía mapear a admin: %+v", admin)
	}
	if admin.GetDisplayName() != "Beto" {
		t.Fatalf("display_name sin apellido esperado Beto, obtenido %q", admin.GetDisplayName())
	}

	member := byRemote["u3"]
	if member == nil || member.GetRole() != "member" {
		t.Fatalf("el miembro debía mapear a member: %+v", member)
	}
	if member.GetDisplayName() != "Caro" {
		t.Fatalf("display_name esperado Caro, obtenido %q", member.GetDisplayName())
	}

	self := byRemote["u4"]
	if self == nil || !self.GetIsSelf() {
		t.Fatalf("el usuario propio debía marcarse is_self: %+v", self)
	}
	if self.GetRole() != "member" {
		t.Fatalf("rol propio esperado member, obtenido %q", self.GetRole())
	}

	deleted := byRemote["u99"]
	if deleted == nil || deleted.GetRole() != "member" || deleted.GetDisplayName() != "" {
		t.Fatalf("la cuenta borrada debía conservarse sin nombre: %+v", deleted)
	}
}

func chatParticipants() []tg.ChatParticipantClass {
	return []tg.ChatParticipantClass{
		&tg.ChatParticipantCreator{UserID: 1},
		&tg.ChatParticipantAdmin{UserID: 2},
		&tg.ChatParticipant{UserID: 3},
		&tg.ChatParticipant{UserID: 4},
	}
}

func TestBuildChatGroupInfoMapsMembers(t *testing.T) {
	resp := buildChatGroupInfo("Amigos", "Grupo básico", chatParticipants(), channelUsers())

	if resp.GetTitle() != "Amigos" {
		t.Fatalf("title inesperado: %q", resp.GetTitle())
	}
	if resp.GetDescription() != "Grupo básico" {
		t.Fatalf("description inesperada: %q", resp.GetDescription())
	}
	if got := len(resp.GetParticipants()); got != 4 {
		t.Fatalf("se esperaban 4 participantes, obtenidos %d", got)
	}
	if resp.GetMemberCount() != 4 {
		t.Fatalf("member_count debía contar los devueltos: %d", resp.GetMemberCount())
	}
	if resp.GetSelfRole() != "member" {
		t.Fatalf("self_role esperado member, obtenido %q", resp.GetSelfRole())
	}

	roles := map[string]string{}
	for _, participant := range resp.GetParticipants() {
		roles[participant.GetRemoteId()] = participant.GetRole()
	}
	want := map[string]string{"u1": "owner", "u2": "admin", "u3": "member", "u4": "member"}
	for remoteID, role := range want {
		if roles[remoteID] != role {
			t.Fatalf("rol de %s esperado %s, obtenido %q (todos: %+v)", remoteID, role, roles[remoteID], roles)
		}
	}
}

func TestBuildGroupInfoToleratesEmptyGroup(t *testing.T) {
	channelResp := buildChannelGroupInfo("Vacío", "", nil, nil)
	if len(channelResp.GetParticipants()) != 0 || channelResp.GetMemberCount() != 0 {
		t.Fatalf("canal vacío debía tener cero miembros: %+v", channelResp)
	}
	if channelResp.GetSelfRole() != "unknown" {
		t.Fatalf("sin usuario propio el rol debía ser unknown, obtenido %q", channelResp.GetSelfRole())
	}

	chatResp := buildChatGroupInfo("Vacío", "", nil, nil)
	if len(chatResp.GetParticipants()) != 0 || chatResp.GetMemberCount() != 0 {
		t.Fatalf("chat vacío debía tener cero miembros: %+v", chatResp)
	}
	if chatResp.GetSelfRole() != "unknown" {
		t.Fatalf("sin usuario propio el rol debía ser unknown, obtenido %q", chatResp.GetSelfRole())
	}
}

// withClient builds a plugin that looks connected without opening a network session.
func withClient(t *testing.T) *TelegramPlugin {
	t.Helper()
	p := NewTelegramPlugin()
	p.mu.Lock()
	p.client = &telegram.Client{}
	p.connected = true
	p.mu.Unlock()
	return p
}

func TestGetGroupInfoGuards(t *testing.T) {
	t.Run("sin cliente conectado", func(t *testing.T) {
		_, err := NewTelegramPlugin().GetGroupInfo(context.Background(), &conduitv1.PluginGetGroupInfoRequest{
			ChatId: "g1",
		})
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("se esperaba FailedPrecondition, obtenido %v", err)
		}
	})

	t.Run("chat_id vacío", func(t *testing.T) {
		_, err := withClient(t).GetGroupInfo(context.Background(), &conduitv1.PluginGetGroupInfoRequest{})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("se esperaba InvalidArgument, obtenido %v", err)
		}
	})

	t.Run("peer desconocido", func(t *testing.T) {
		_, err := withClient(t).GetGroupInfo(context.Background(), &conduitv1.PluginGetGroupInfoRequest{
			ChatId: "g404",
		})
		if status.Code(err) != codes.NotFound {
			t.Fatalf("se esperaba NotFound, obtenido %v", err)
		}
	})

	t.Run("peer que no es grupo", func(t *testing.T) {
		p := withClient(t)
		p.rememberPeer(&peerInfo{
			remoteID: "u7",
			kind:     kindUser,
			id:       7,
			peer:     &tg.InputPeerUser{UserID: 7},
		})
		_, err := p.GetGroupInfo(context.Background(), &conduitv1.PluginGetGroupInfoRequest{ChatId: "u7"})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("se esperaba InvalidArgument, obtenido %v", err)
		}
	})
}

func TestManifestDeclaresGroupInfoCapability(t *testing.T) {
	manifest, err := NewTelegramPlugin().GetManifest(context.Background(), &conduitv1.GetManifestRequest{})
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	for _, capability := range manifest.GetCapabilities() {
		if capability == "group_info" {
			return
		}
	}
	t.Fatalf("el manifest no declara group_info: %v", manifest.GetCapabilities())
}
