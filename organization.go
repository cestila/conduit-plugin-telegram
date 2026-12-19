package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/tg"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// folderFilterJSON es el contenido de Folder.filter_json para carpetas TG:
// flags de inclusión/exclusión y listas de peers por id remoto.
type folderFilterJSON struct {
	Contacts        bool     `json:"contacts,omitempty"`
	NonContacts     bool     `json:"non_contacts,omitempty"`
	Groups          bool     `json:"groups,omitempty"`
	Broadcasts      bool     `json:"broadcasts,omitempty"`
	Bots            bool     `json:"bots,omitempty"`
	ExcludeMuted    bool     `json:"exclude_muted,omitempty"`
	ExcludeRead     bool     `json:"exclude_read,omitempty"`
	ExcludeArchived bool     `json:"exclude_archived,omitempty"`
	Include         []string `json:"include,omitempty"`
	Exclude         []string `json:"exclude,omitempty"`
	Pinned          []string `json:"pinned,omitempty"`
}

func inputPeerRemoteID(ip tg.InputPeerClass) string {
	switch v := ip.(type) {
	case *tg.InputPeerUser:
		return userRemoteID(v.UserID)
	case *tg.InputPeerChat:
		return groupRemoteID(v.ChatID)
	case *tg.InputPeerChannel:
		return channelRemoteID(v.ChannelID)
	}
	return ""
}

// folderFromDialogFilter convierte una carpeta de Telegram (DialogFilter) en
// el Folder del contrato; position es el orden 1-based en la lista del servidor.
func folderFromDialogFilter(p *TelegramPlugin, df *tg.DialogFilter, position int, accountID string) *conduitv1.Folder {
	if df == nil {
		return nil
	}
	filter := folderFilterJSON{
		Contacts:        df.Contacts,
		NonContacts:     df.NonContacts,
		Groups:          df.Groups,
		Broadcasts:      df.Broadcasts,
		Bots:            df.Bots,
		ExcludeMuted:    df.ExcludeMuted,
		ExcludeRead:     df.ExcludeRead,
		ExcludeArchived: df.ExcludeArchived,
	}
	for _, ip := range df.IncludePeers {
		if id := inputPeerRemoteID(ip); id != "" {
			filter.Include = append(filter.Include, id)
		}
	}
	for _, ip := range df.ExcludePeers {
		if id := inputPeerRemoteID(ip); id != "" {
			filter.Exclude = append(filter.Exclude, id)
		}
	}
	for _, ip := range df.PinnedPeers {
		if id := inputPeerRemoteID(ip); id != "" {
			filter.Pinned = append(filter.Pinned, id)
		}
	}
	raw, _ := json.Marshal(filter)
	return &conduitv1.Folder{
		Provider:   "telegram",
		AccountId:  accountID,
		RemoteId:   strconv.Itoa(df.ID),
		Title:      df.Title.Text,
		Position:   int32(position),
		FilterJson: string(raw),
	}
}

// buildDialogFilter arma el DialogFilter de Telegram a partir de un Folder.
// lookup resuelve el peer cacheado para cada id remoto de las listas.
func buildDialogFilter(folder *conduitv1.Folder, lookup func(string) *peerInfo) (*tg.DialogFilter, error) {
	if folder == nil || strings.TrimSpace(folder.GetTitle()) == "" {
		return nil, fmt.Errorf("la carpeta necesita un título")
	}
	id, _ := strconv.Atoi(strings.TrimSpace(folder.GetRemoteId()))
	var flt folderFilterJSON
	if raw := strings.TrimSpace(folder.GetFilterJson()); raw != "" {
		if err := json.Unmarshal([]byte(raw), &flt); err != nil {
			return nil, fmt.Errorf("filter_json inválido: %w", err)
		}
	}
	resolve := func(ids []string) []tg.InputPeerClass {
		peers := make([]tg.InputPeerClass, 0, len(ids))
		for _, rid := range ids {
			if lookup == nil {
				continue
			}
			if info := lookup(rid); info != nil && info.peer != nil {
				peers = append(peers, info.peer)
			}
		}
		return peers
	}
	df := &tg.DialogFilter{
		ID:           id,
		Title:        tg.TextWithEntities{Text: strings.TrimSpace(folder.GetTitle())},
		IncludePeers: resolve(flt.Include),
		ExcludePeers: resolve(flt.Exclude),
		PinnedPeers:  resolve(flt.Pinned),
	}
	if flt.Contacts {
		df.SetContacts(true)
	}
	if flt.NonContacts {
		df.SetNonContacts(true)
	}
	if flt.Groups {
		df.SetGroups(true)
	}
	if flt.Broadcasts {
		df.SetBroadcasts(true)
	}
	if flt.Bots {
		df.SetBots(true)
	}
	if flt.ExcludeMuted {
		df.SetExcludeMuted(true)
	}
	if flt.ExcludeRead {
		df.SetExcludeRead(true)
	}
	if flt.ExcludeArchived {
		df.SetExcludeArchived(true)
	}
	return df, nil
}

// UpdateConversationState aplica el estado del chat en Telegram: archivar
// (folders.editPeerFolders id 1), fijar (toggleDialogPin), silenciar
// (account.updateNotifySettings), no leído (markDialogUnread) y TTL
// (messages.setHistoryTTL).
func (p *TelegramPlugin) UpdateConversationState(ctx context.Context, req *conduitv1.PluginConversationStateRequest) (*conduitv1.PluginConversationStateResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	info := p.lookupPeer(req.GetRemoteChatId())
	if info == nil || info.peer == nil {
		return &conduitv1.PluginConversationStateResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	api := client.API()
	if req.GetSetArchived() {
		folderID := 0
		if req.GetArchived() {
			folderID = 1
		}
		if _, err := api.FoldersEditPeerFolders(ctx, []tg.InputFolderPeer{{Peer: info.peer, FolderID: folderID}}); err != nil {
			return &conduitv1.PluginConversationStateResponse{Success: false, ErrorMessage: fmt.Sprintf("error archivando el chat: %v", err)}, nil
		}
	}
	if req.GetSetPinned() {
		pinReq := &tg.MessagesToggleDialogPinRequest{Peer: &tg.InputDialogPeer{Peer: info.peer}}
		pinReq.SetPinned(req.GetPinned())
		if _, err := api.MessagesToggleDialogPin(ctx, pinReq); err != nil {
			return &conduitv1.PluginConversationStateResponse{Success: false, ErrorMessage: fmt.Sprintf("error fijando el chat: %v", err)}, nil
		}
	}
	if req.GetSetMuted() {
		muteUntil := 0
		switch {
		case req.GetMutedUntilUnix() < 0:
			muteUntil = 2147483647
		case req.GetMutedUntilUnix() > 0:
			muteUntil = int(req.GetMutedUntilUnix())
		}
		settings := tg.InputPeerNotifySettings{}
		settings.SetShowPreviews(true)
		settings.SetSilent(muteUntil > int(time.Now().Unix()))
		settings.SetMuteUntil(muteUntil)
		if _, err := api.AccountUpdateNotifySettings(ctx, &tg.AccountUpdateNotifySettingsRequest{
			Peer:     &tg.InputNotifyPeer{Peer: info.peer},
			Settings: settings,
		}); err != nil {
			return &conduitv1.PluginConversationStateResponse{Success: false, ErrorMessage: fmt.Sprintf("error silenciando el chat: %v", err)}, nil
		}
	}
	if req.GetSetUnreadMarked() {
		unreadReq := &tg.MessagesMarkDialogUnreadRequest{Peer: &tg.InputDialogPeer{Peer: info.peer}}
		unreadReq.SetUnread(req.GetUnreadMarked())
		if _, err := api.MessagesMarkDialogUnread(ctx, unreadReq); err != nil {
			return &conduitv1.PluginConversationStateResponse{Success: false, ErrorMessage: fmt.Sprintf("error marcando el chat como no leído: %v", err)}, nil
		}
	}
	if req.GetSetDisappearingTtl() {
		period := req.GetDisappearingTtlSeconds()
		if period < 0 {
			period = 0
		}
		if _, err := api.MessagesSetHistoryTTL(ctx, &tg.MessagesSetHistoryTTLRequest{Peer: info.peer, Period: int(period)}); err != nil {
			return &conduitv1.PluginConversationStateResponse{Success: false, ErrorMessage: fmt.Sprintf("error fijando el temporizador: %v", err)}, nil
		}
	}
	return &conduitv1.PluginConversationStateResponse{Success: true}, nil
}

// DeleteConversation borra (revoke) o vacía (justClear) el historial del chat.
func (p *TelegramPlugin) DeleteConversation(ctx context.Context, req *conduitv1.PluginDeleteConversationRequest) (*conduitv1.PluginDeleteConversationResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	info := p.lookupPeer(req.GetRemoteChatId())
	if info == nil || info.peer == nil {
		return &conduitv1.PluginDeleteConversationResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	delReq := &tg.MessagesDeleteHistoryRequest{Peer: info.peer}
	if req.GetClearOnly() {
		delReq.SetJustClear(true)
	} else {
		delReq.SetRevoke(true)
	}
	if _, err := client.API().MessagesDeleteHistory(ctx, delReq); err != nil {
		return &conduitv1.PluginDeleteConversationResponse{Success: false, ErrorMessage: fmt.Sprintf("error borrando el historial: %v", err)}, nil
	}
	return &conduitv1.PluginDeleteConversationResponse{Success: true}, nil
}

// ListFolders lee las carpetas de Telegram (messages.getDialogFilters).
func (p *TelegramPlugin) ListFolders(ctx context.Context, req *conduitv1.PluginFolderListRequest) (*conduitv1.PluginFolderListResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	res, err := client.API().MessagesGetDialogFilters(ctx)
	if err != nil {
		return &conduitv1.PluginFolderListResponse{ErrorMessage: fmt.Sprintf("error leyendo carpetas: %v", err)}, nil
	}
	folders := make([]*conduitv1.Folder, 0, len(res.Filters))
	for i, fc := range res.Filters {
		df, ok := fc.(*tg.DialogFilter)
		if !ok || df == nil {
			continue
		}
		if f := folderFromDialogFilter(p, df, i+1, req.GetAccountId()); f != nil {
			folders = append(folders, f)
		}
	}
	return &conduitv1.PluginFolderListResponse{Folders: folders}, nil
}

// UpdateFolder crea, actualiza o borra una carpeta de Telegram
// (messages.updateDialogFilter). Para carpetas nuevas asigna el siguiente id libre.
func (p *TelegramPlugin) UpdateFolder(ctx context.Context, req *conduitv1.PluginUpdateFolderRequest) (*conduitv1.PluginUpdateFolderResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	folder := req.GetFolder()
	if folder == nil {
		return &conduitv1.PluginUpdateFolderResponse{Success: false, ErrorMessage: "carpeta vacía"}, nil
	}
	id, err := strconv.Atoi(strings.TrimSpace(folder.GetRemoteId()))
	if err != nil || id <= 0 {
		id = 0
		if !req.GetDelete() {
			id = p.nextFolderID(ctx)
		}
	}
	updReq := &tg.MessagesUpdateDialogFilterRequest{ID: id}
	if !req.GetDelete() {
		df, buildErr := buildDialogFilter(folder, p.lookupPeer)
		if buildErr != nil {
			return &conduitv1.PluginUpdateFolderResponse{Success: false, ErrorMessage: buildErr.Error()}, nil
		}
		df.ID = id
		updReq.SetFilter(df)
	}
	if _, err := client.API().MessagesUpdateDialogFilter(ctx, updReq); err != nil {
		action := "guardando"
		if req.GetDelete() {
			action = "borrando"
		}
		return &conduitv1.PluginUpdateFolderResponse{Success: false, ErrorMessage: fmt.Sprintf("error %s la carpeta: %v", action, err)}, nil
	}
	out := folder
	if !req.GetDelete() {
		// Copia campo a campo: los mensajes protobuf contienen un mutex que vet
		// rechaza al copiarse por valor (copylocks).
		out = &conduitv1.Folder{
			Id:         folder.GetId(),
			Provider:   folder.GetProvider(),
			AccountId:  folder.GetAccountId(),
			RemoteId:   strconv.Itoa(id),
			Title:      folder.GetTitle(),
			Position:   folder.GetPosition(),
			FilterJson: folder.GetFilterJson(),
		}
	}
	return &conduitv1.PluginUpdateFolderResponse{Success: true, Folder: out}, nil
}

// nextFolderID elige el siguiente id de carpeta libre (2..255).
func (p *TelegramPlugin) nextFolderID(ctx context.Context) int {
	client := p.currentClient()
	if client == nil {
		return 2
	}
	res, err := client.API().MessagesGetDialogFilters(ctx)
	if err != nil || res == nil {
		return 2
	}
	used := map[int]bool{}
	maxID := 1
	for _, fc := range res.Filters {
		if df, ok := fc.(*tg.DialogFilter); ok && df != nil {
			used[df.ID] = true
			if df.ID > maxID {
				maxID = df.ID
			}
		}
	}
	for id := 2; id <= 255; id++ {
		if !used[id] {
			return id
		}
	}
	return maxID + 1
}
