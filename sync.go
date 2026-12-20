package main

import (
	"context"
	"fmt"
	"log"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
)

// peerKind distingue usuarios, grupos básicos y canales/supergrupos.
type peerKind string

const (
	kindUser    peerKind = "user"
	kindGroup   peerKind = "group"
	kindChannel peerKind = "channel"
)

// peerInfo guarda lo necesario para volver a hablarle a un chat de Telegram.
type peerInfo struct {
	remoteID    string
	kind        peerKind
	id          int64
	title       string
	username    string
	phone       string
	channelType string
	peer        tg.InputPeerClass
	topicID     int
	isBot       bool
	isSelf      bool
}

// rememberPeer registra un chat para poder enviarle mensajes después.
func (p *TelegramPlugin) rememberPeer(info *peerInfo) {
	if info == nil || info.remoteID == "" || info.peer == nil {
		return
	}
	p.mu.Lock()
	p.peers[info.remoteID] = info
	if digits := digitsOf(info.remoteID); digits != "" {
		p.peersByID[digits] = info
	}
	p.mu.Unlock()
}

// lookupPeer devuelve el chat registrado con ese identificador remoto.
//
// El core normaliza los identificadores como si fueran teléfonos, así que un
// chat "u123" puede volver como "+123" y perderse. Se busca por el
// identificador exacto y, si no aparece, por sus dígitos.
func (p *TelegramPlugin) lookupPeer(remoteID string) *peerInfo {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if info, ok := p.peers[remoteID]; ok {
		return info
	}
	if chanRemoteID, topicID, isTopic := parseTopicRemoteID(remoteID); isTopic {
		if _, deleted := p.deletedTopics[remoteID]; deleted {
			return nil // un tema borrado no se sintetiza: ya no existe en el foro
		}
		var parent *peerInfo
		if pChan, ok := p.peers[chanRemoteID]; ok {
			parent = pChan
		} else if digits := digitsOf(chanRemoteID); digits != "" {
			parent = p.peersByID[digits]
		}
		if parent != nil {
			return &peerInfo{
				remoteID:    remoteID,
				kind:        parent.kind,
				id:          parent.id,
				title:       parent.title,
				username:    parent.username,
				phone:       parent.phone,
				channelType: "forum",
				peer:        parent.peer,
				topicID:     topicID,
			}
		}
	}
	return p.peersByID[digitsOf(remoteID)]
}

// topicRemoteID construye el identificador remoto de un tema dentro de un canal.
func topicRemoteID(channelRemoteID string, topicID int) string {
	return fmt.Sprintf("%s_topic_%d", channelRemoteID, topicID)
}

// parseTopicRemoteID extrae el identificador del canal padre y el ID del tema.
func parseTopicRemoteID(remoteID string) (string, int, bool) {
	idx := strings.Index(remoteID, "_topic_")
	if idx == -1 {
		return remoteID, 0, false
	}
	tID, err := strconv.Atoi(remoteID[idx+len("_topic_"):])
	if err != nil || tID <= 0 {
		return remoteID, 0, false
	}
	return remoteID[:idx], tID, true
}

// hasRegisteredPeer informa si un identificador fue registrado explícitamente en memoria.
func (p *TelegramPlugin) hasRegisteredPeer(remoteID string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	_, ok := p.peers[remoteID]
	return ok
}

// registeredPeer devuelve el peer registrado explícitamente (no sintetizado).
func (p *TelegramPlugin) registeredPeer(remoteID string) *peerInfo {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.peers[remoteID]
}

// digitsOf deja solo los dígitos de un identificador remoto.
func digitsOf(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// remoteIDForPeer traduce un peer de Telegram al identificador remoto estable.
func remoteIDForPeer(peer tg.PeerClass) (string, peerKind, int64) {
	switch v := peer.(type) {
	case *tg.PeerUser:
		return userRemoteID(v.UserID), kindUser, v.UserID
	case *tg.PeerChat:
		return groupRemoteID(v.ChatID), kindGroup, v.ChatID
	case *tg.PeerChannel:
		return channelRemoteID(v.ChannelID), kindChannel, v.ChannelID
	}
	return "", "", 0
}

func userRemoteID(id int64) string    { return "u" + strconv.FormatInt(id, 10) }
func groupRemoteID(id int64) string   { return "g" + strconv.FormatInt(id, 10) }
func channelRemoteID(id int64) string { return "c" + strconv.FormatInt(id, 10) }

// syncDialogs lista los chats reales de la cuenta y los publica al core.
func (p *TelegramPlugin) syncDialogs(ctx context.Context, client *telegram.Client) {
	p.syncDialogsAPI(ctx, client.API())
}

const (
	// dialogsPageLimit es el tamaño de página de messages.getDialogs.
	dialogsPageLimit = 100
	// maxDialogPages acota la paginación para no iterar sin fin.
	maxDialogPages = 50
	// mainFolderID es la carpeta por defecto de Telegram.
	mainFolderID = 0
	// archiveFolderID es la carpeta Archivo. Sin listarla, un grupo archivado nunca se
	// registra como peer y cualquier acción sobre él (marcar leído, enviar) responde
	// "chat de Telegram desconocido" para siempre.
	archiveFolderID = 1
	// secondArchiveFolderID es la segunda carpeta de archivo que Telegram permite
	// (FolderID 2). Los chats guardados ahí fallan igual que los del primer archivo.
	secondArchiveFolderID = 2
)

// dialogsAPI es la parte de la API de Telegram que usa la sincronización de chats.
// *tg.Client la satisface; los tests inyectan un doble.
type dialogsAPI interface {
	MessagesGetDialogs(ctx context.Context, request *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error)
	MessagesGetForumTopics(ctx context.Context, request *tg.MessagesGetForumTopicsRequest) (*tg.MessagesForumTopics, error)
	MessagesGetHistory(ctx context.Context, request *tg.MessagesGetHistoryRequest) (tg.MessagesMessagesClass, error)
}

// syncDialogsAPI implementa syncDialogs sobre una API inyectable: recorre la carpeta
// principal y después la carpeta Archivo, porque los chats archivados también reciben
// mensajes y hay que operarlos (por ejemplo marcar leídos).
func (p *TelegramPlugin) syncDialogsAPI(ctx context.Context, api dialogsAPI) {
	p.mu.Lock()
	p.lastDialogSync = time.Now()
	p.mu.Unlock()

	for _, folderID := range []int{mainFolderID, archiveFolderID, secondArchiveFolderID} {
		p.syncDialogFolder(ctx, api, folderID)
	}
}

// syncDialogFolder pagina una sola carpeta de diálogos (0 principal, 1 archivo).
func (p *TelegramPlugin) syncDialogFolder(ctx context.Context, api dialogsAPI, folderID int) {
	req := &tg.MessagesGetDialogsRequest{
		OffsetPeer: &tg.InputPeerEmpty{},
		Limit:      dialogsPageLimit,
		FolderID:   folderID,
	}
	for page := 0; page < maxDialogPages; page++ {
		res, err := api.MessagesGetDialogs(ctx, req)
		if err != nil {
			log.Printf("⚠️ no se pudieron listar los chats de Telegram: %v", err)
			return
		}

		var users []tg.UserClass
		var chats []tg.ChatClass
		var dialogs []tg.DialogClass
		var messages []tg.MessageClass
		more := false
		switch d := res.(type) {
		case *tg.MessagesDialogs:
			dialogs, users, chats, messages = d.Dialogs, d.Users, d.Chats, d.Messages
		case *tg.MessagesDialogsSlice:
			dialogs, users, chats, messages = d.Dialogs, d.Users, d.Chats, d.Messages
			more = true
		}

		p.applyUsers(users)
		p.applyChats(ctx, api, chats)
		p.publishUnreadDialogs(dialogs, messages)

		// Una página corta (o la respuesta completa sin "slice") es la última.
		if !more || len(dialogs) < dialogsPageLimit {
			return
		}
		next := nextDialogsRequest(dialogs, messages, users, chats)
		if next == nil || (next.OffsetDate == req.OffsetDate && next.OffsetID == req.OffsetID && sameInputPeer(next.OffsetPeer, req.OffsetPeer)) {
			return // sin progreso: evita iterar sobre la misma página
		}
		next.FolderID = folderID
		req = next
	}
	log.Printf("⚠️ se alcanzó el límite de %d páginas de chats de Telegram (carpeta %d)", maxDialogPages, folderID)
}

// nextDialogsRequest arma la petición de la página siguiente a partir del último
// diálogo (offset_date/offset_id/offset_peer). Devuelve nil si no puede resolverse.
func nextDialogsRequest(dialogs []tg.DialogClass, messages []tg.MessageClass, users []tg.UserClass, chats []tg.ChatClass) *tg.MessagesGetDialogsRequest {
	last, ok := dialogs[len(dialogs)-1].(*tg.Dialog)
	if !ok || last == nil {
		return nil
	}
	offsetPeer := inputPeerForDialog(last.Peer, users, chats)
	if offsetPeer == nil {
		return nil
	}
	req := &tg.MessagesGetDialogsRequest{
		OffsetPeer: offsetPeer,
		OffsetID:   last.TopMessage,
		Limit:      dialogsPageLimit,
	}
	for _, mc := range messages {
		if msg, ok := mc.(*tg.Message); ok && msg != nil && msg.ID == last.TopMessage && samePeer(msg.PeerID, last.Peer) {
			req.OffsetDate = msg.Date
			break
		}
		if msg, ok := mc.(*tg.MessageService); ok && msg != nil && msg.ID == last.TopMessage && samePeer(msg.PeerID, last.Peer) {
			req.OffsetDate = msg.Date
			break
		}
	}
	return req
}

// samePeer compara dos peers de Telegram por tipo e id.
// peerMessageKey identifica un mensaje de forma única: (peer, id).
type peerMessageKey struct {
	peer int64
	id   int
}

// messageKeyFor arma la clave de un mensaje a partir de su peer e id.
func messageKeyFor(peer tg.PeerClass, id int) (peerMessageKey, bool) {
	switch v := peer.(type) {
	case *tg.PeerUser:
		return peerMessageKey{peer: v.UserID, id: id}, true
	case *tg.PeerChat:
		return peerMessageKey{peer: v.ChatID, id: id}, true
	case *tg.PeerChannel:
		return peerMessageKey{peer: v.ChannelID, id: id}, true
	}
	return peerMessageKey{}, false
}

func samePeer(a, b tg.PeerClass) bool {
	ra, _, ia := remoteIDForPeer(a)
	rb, _, ib := remoteIDForPeer(b)
	return ra != "" && ra == rb && ia == ib
}

// sameInputPeer compara dos InputPeer por tipo e id.
func sameInputPeer(a, b tg.InputPeerClass) bool {
	switch x := a.(type) {
	case *tg.InputPeerUser:
		y, ok := b.(*tg.InputPeerUser)
		return ok && x.UserID == y.UserID
	case *tg.InputPeerChat:
		y, ok := b.(*tg.InputPeerChat)
		return ok && x.ChatID == y.ChatID
	case *tg.InputPeerChannel:
		y, ok := b.(*tg.InputPeerChannel)
		return ok && x.ChannelID == y.ChannelID
	}
	return false
}

// inputPeerForDialog resuelve el InputPeer (con access hash) de un diálogo.
func inputPeerForDialog(peer tg.PeerClass, users []tg.UserClass, chats []tg.ChatClass) tg.InputPeerClass {
	switch v := peer.(type) {
	case *tg.PeerUser:
		for _, uc := range users {
			if u, ok := uc.(*tg.User); ok && u != nil && u.ID == v.UserID {
				return &tg.InputPeerUser{UserID: u.ID, AccessHash: u.AccessHash}
			}
		}
	case *tg.PeerChat:
		return &tg.InputPeerChat{ChatID: v.ChatID}
	case *tg.PeerChannel:
		for _, cc := range chats {
			if c, ok := cc.(*tg.Channel); ok && c != nil && c.ID == v.ChannelID {
				return &tg.InputPeerChannel{ChannelID: c.ID, AccessHash: c.AccessHash}
			}
		}
	}
	return nil
}

// publishUnreadDialogs publica el último mensaje de los chats con no leídos.
// Sin esto, lo que llegó mientras el daemon estaba apagado no aparece: el chat
// se sincroniza como contacto, pero su contenido queda vacío hasta abrirlo.
func (p *TelegramPlugin) publishUnreadDialogs(dialogs []tg.DialogClass, messages []tg.MessageClass) {
	if len(dialogs) == 0 || len(messages) == 0 {
		return
	}

	// Los ids de mensaje sólo son únicos dentro de un chat: la clave incluye el peer.
	byPeerID := make(map[peerMessageKey]*tg.Message, len(messages))
	for _, mc := range messages {
		if msg, ok := mc.(*tg.Message); ok && msg != nil {
			if key, ok := messageKeyFor(msg.PeerID, msg.ID); ok {
				byPeerID[key] = msg
			}
		}
	}

	for _, dc := range dialogs {
		dialog, ok := dc.(*tg.Dialog)
		if !ok || dialog == nil || dialog.UnreadCount == 0 {
			continue
		}
		key, ok := messageKeyFor(dialog.Peer, dialog.TopMessage)
		if !ok {
			continue
		}
		msg, ok := byPeerID[key]
		if !ok || msg.Out {
			continue
		}
		p.handleMessage(nil, msg)
	}
}

// applyUsers publica los contactos humanos de la cuenta.
func (p *TelegramPlugin) applyUsers(users []tg.UserClass) {
	for _, info := range p.cacheUsers(users) {
		p.emit(&conduitv1.PluginEvent{
			EventType:       "contact.sync",
			RemoteSenderId:  info.remoteID,
			SenderName:      info.title,
			Body:            info.username,
			SentAtUnix:      nowUnix(),
			ContentType:     "text",
			RemoteMessageId: "contact-" + info.remoteID,
			IdentityPhone:   info.phone,
		})
	}
}

// cacheUsers filters out self, deleted, and bot accounts, caches human 1:1 users,
// and returns the cached peer entries.
func (p *TelegramPlugin) cacheUsers(users []tg.UserClass) []*peerInfo {
	cached := make([]*peerInfo, 0, len(users))
	for _, uc := range users {
		user, ok := uc.(*tg.User)
		if !ok || user == nil || user.Self || user.Deleted || user.Bot {
			continue
		}

		remoteID := userRemoteID(user.ID)
		displayName := strings.TrimSpace(strings.TrimSpace(user.FirstName) + " " + strings.TrimSpace(user.LastName))
		if displayName == "" {
			displayName = user.Username
		}
		if displayName == "" {
			displayName = remoteID
		}

		info := &peerInfo{
			remoteID: remoteID,
			kind:     kindUser,
			id:       user.ID,
			title:    displayName,
			username: user.Username,
			phone:    user.Phone,
			peer:     &tg.InputPeerUser{UserID: user.ID, AccessHash: user.AccessHash},
		}
		p.rememberPeer(info)
		cached = append(cached, info)
	}
	return cached
}

// cachedUserContacts returns all cached 1:1 human user peers as PluginContacts.
func (p *TelegramPlugin) cachedUserContacts(accountID string) []*conduitv1.PluginContact {
	p.mu.RLock()
	defer p.mu.RUnlock()

	contacts := make([]*conduitv1.PluginContact, 0, len(p.peers))
	for _, info := range p.peers {
		if info == nil || info.kind != kindUser || info.topicID != 0 || info.isBot || info.isSelf {
			continue
		}
		contacts = append(contacts, &conduitv1.PluginContact{
			AccountId:   accountID,
			RemoteId:    info.remoteID,
			DisplayName: info.title,
			Phone:       info.phone,
			Handle:      info.username,
		})
	}
	sort.Slice(contacts, func(i, j int) bool {
		return contacts[i].RemoteId < contacts[j].RemoteId
	})
	return contacts
}

// SyncContacts fetches contacts via MTProto (when connected) and returns all
// cached 1:1 human user contacts, excluding bots, channels, and groups.
func (p *TelegramPlugin) SyncContacts(ctx context.Context, req *conduitv1.SyncContactsRequest) (*conduitv1.PluginSyncContactsResponse, error) {
	p.mu.RLock()
	client := p.client
	connected := p.connected
	accountID := req.GetAccountId()
	p.mu.RUnlock()

	if client != nil && connected {
		res, err := client.API().ContactsGetContacts(ctx, 0)
		if err != nil {
			return &conduitv1.PluginSyncContactsResponse{
				Error: fmt.Sprintf("contacts.getContacts failed: %v", err),
			}, nil
		}
		if contacts, ok := res.(*tg.ContactsContacts); ok {
			p.cacheUsers(contacts.Users)
		}
	}

	contacts := p.cachedUserContacts(accountID)
	if client != nil && connected {
		api := client.API()
		for _, c := range contacts {
			if c == nil {
				continue
			}
			if info := p.lookupPeer(c.RemoteId); info != nil {
				if input, ok := info.peer.(*tg.InputPeerUser); ok && input != nil {
					c.AvatarUrl = p.resolveUserAvatarURL(ctx, api, input.UserID, input.AccessHash)
				}
			}
		}
	}
	return &conduitv1.PluginSyncContactsResponse{
		Contacts: contacts,
	}, nil
}

// applyChats publica grupos y canales respetando la jerarquía del servidor.
func (p *TelegramPlugin) applyChats(ctx context.Context, api dialogsAPI, chats []tg.ChatClass) {
	for _, cc := range chats {
		switch chat := cc.(type) {
		case *tg.Chat:
			remoteID := groupRemoteID(chat.ID)
			groupInfo := &peerInfo{
				remoteID: remoteID,
				kind:     kindGroup,
				id:       chat.ID,
				title:    chat.Title,
				peer:     &tg.InputPeerChat{ChatID: chat.ID},
			}
			p.rememberPeer(groupInfo)
			groupAvatar := ""
			if client := p.currentClient(); client != nil {
				groupAvatar = p.resolveChatAvatarURL(ctx, client.API(), groupInfo)
			}

			p.emit(&conduitv1.PluginEvent{
				EventType:       "contact.sync",
				RemoteSenderId:  remoteID,
				SenderName:      chat.Title,
				Body:            "group",
				SentAtUnix:      nowUnix(),
				ChannelType:     "group",
				ChannelName:     chat.Title,
				RemoteMessageId: "group-" + remoteID,
				AvatarUrl:       groupAvatar,
			})

		case *tg.Channel:
			remoteID := channelRemoteID(chat.ID)
			channelType := channelTypeFor(chat)

			channelInfo := &peerInfo{
				remoteID:    remoteID,
				kind:        kindChannel,
				id:          chat.ID,
				title:       chat.Title,
				username:    chat.Username,
				channelType: channelType,
				peer:        &tg.InputPeerChannel{ChannelID: chat.ID, AccessHash: chat.AccessHash},
			}
			p.rememberPeer(channelInfo)
			channelAvatar := ""
			if client := p.currentClient(); client != nil {
				channelAvatar = p.resolveChatAvatarURL(ctx, client.API(), channelInfo)
			}

			if chat.Forum {
				// Un foro nunca se publica como canal con el nombre del grupo: sus
				// mensajes viven en temas. Con error de API no se emite nada; con
				// lista vacía syncForumTopics publica el tema General.
				if api != nil {
					if _, err := p.syncForumTopics(ctx, api, chat); err != nil {
						log.Printf("⚠️ foro %s omitido: sin temas por error de API", chat.Title)
					}
				}
				continue
			}

			p.emit(&conduitv1.PluginEvent{
				EventType:       "channel.sync",
				RemoteSenderId:  remoteID,
				SenderName:      chat.Title,
				ServerId:        remoteID,
				ServerName:      chat.Title,
				ChannelName:     chat.Title,
				ChannelType:     channelType,
				SentAtUnix:      nowUnix(),
				RemoteMessageId: "channel-" + remoteID,
				AvatarUrl:       channelAvatar,
			})
		}
	}
}

// applyForumTopics publica los temas de un foro como canales hijos y recuerda sus peers.
//
// El nombre de cada tema se resuelve en este orden, de lo más barato a lo más caro:
// el propio tema, los mensajes de servicio create/edit de la respuesta de
// messages.getForumTopics y, solo si ambos fallan, una única lectura acotada del
// mensaje raíz del tema. Nunca se inventa un nombre: un tema sin título no se
// publica (sigue en la lista viva del reconcile) hasta que su nombre se conozca.
func (p *TelegramPlugin) applyForumTopics(ctx context.Context, api dialogsAPI, serverRemoteID, serverTitle string, parentPeer tg.InputPeerClass, list forumTopicList) int {
	topics := list.topics
	hasTopic1 := false
	for _, tc := range topics {
		if t, ok := tc.(*tg.ForumTopic); ok && t != nil && t.ID == 1 {
			hasTopic1 = true
			break
		}
	}
	if !hasTopic1 {
		// En Telegram todo foro tiene siempre el tema 'General' (ID 1) no eliminable.
		// Si MessagesGetForumTopics no lo incluye en la lista de temas devueltos,
		// se añade explícitamente para que siempre esté disponible.
		topics = append([]tg.ForumTopicClass{&tg.ForumTopic{
			ID:    1,
			Title: "General",
			Date:  int(nowUnix()),
		}}, topics...)
	}

	titles := collectTopicTitles(list.messages)
	lookedUp := make(map[int]bool)
	var unknown []int
	count := 0
	for _, tc := range topics {
		if deleted, ok := tc.(*tg.ForumTopicDeleted); ok && deleted != nil {
			p.markTopicDeleted(topicRemoteID(serverRemoteID, deleted.ID))
			continue
		}
		topic, ok := tc.(*tg.ForumTopic)
		if !ok || topic == nil {
			continue
		}

		topicTitle, known := topicTitleFor(ctx, api, parentPeer, topic, titles, lookedUp)

		remoteID := topicRemoteID(serverRemoteID, topic.ID)

		p.clearTopicDeleted(remoteID)
		if !known {
			// Sin nombre real no se publica ni se registra: una conversación
			// llamada "Tema N" no existe en Telegram.
			unknown = append(unknown, topic.ID)
			continue
		}
		if info := p.registeredPeer(remoteID); info != nil && strings.TrimSpace(info.title) == topicTitle {
			continue // el nombre no cambió: no se reemite en cada barrido
		}
		p.rememberPeer(&peerInfo{
			remoteID:    remoteID,
			kind:        kindChannel,
			id:          int64(topic.ID),
			title:       topicTitle,
			channelType: "forum",
			peer:        parentPeer,
			topicID:     topic.ID,
		})

		sentAt := int64(topic.Date)
		if sentAt == 0 {
			sentAt = nowUnix()
		}

		p.emit(&conduitv1.PluginEvent{
			EventType:       "channel.sync",
			RemoteSenderId:  remoteID,
			SenderName:      serverTitle,
			ServerId:        serverRemoteID,
			ServerName:      serverTitle,
			ParentChannelId: serverRemoteID,
			ChannelName:     topicTitle,
			ChannelType:     "forum",
			SentAtUnix:      sentAt,
			RemoteMessageId: "topic-" + remoteID,
		})
		count++
	}
	if len(unknown) > 0 {
		// Se registra una sola vez por pasada: el tema sigue vivo y se publicará
		// en cuanto su nombre se conozca.
		log.Printf("⚠️ temas sin título conocido en %s (%s): %v; no se publican hasta conocer su nombre", serverTitle, serverRemoteID, unknown)
	}
	return count
}

// topicTitleFor resuelve el nombre real de un tema. El segundo valor es false
// cuando el nombre sigue siendo desconocido tras agotar las fuentes.
func topicTitleFor(ctx context.Context, api dialogsAPI, parentPeer tg.InputPeerClass, topic *tg.ForumTopic, titles map[int]topicTitle, lookedUp map[int]bool) (string, bool) {
	if title := strings.TrimSpace(topic.Title); title != "" {
		return title, true
	}
	if topic.ID == generalTopicID {
		return "General", true // General es el único nombre que Telegram no edita
	}
	if title := topicTitleFromMessages(titles, topic); title != "" {
		return title, true
	}
	if lookedUp[topic.ID] {
		return "", false
	}
	lookedUp[topic.ID] = true // como mucho una lectura por tema y pasada
	if title := lookupTopicTitle(ctx, api, parentPeer, topic); title != "" {
		return title, true
	}
	return "", false
}

// channelTypeFor clasifica un canal de Telegram para la navegación drill-down.
func channelTypeFor(channel *tg.Channel) string {
	switch {
	case channel.Forum:
		return "forum"
	case channel.Broadcast:
		return "announcement"
	default:
		return "megagroup"
	}
}

// rememberEntities guarda los usuarios y canales que acompañan a un update.
func (p *TelegramPlugin) rememberEntities(e *tg.Entities) {
	if e == nil {
		return
	}
	for _, user := range e.Users {
		if user == nil || user.Deleted {
			continue
		}
		displayName := strings.TrimSpace(strings.TrimSpace(user.FirstName) + " " + strings.TrimSpace(user.LastName))
		if displayName == "" {
			displayName = user.Username
		}
		title := displayName
		if title == "" {
			title = userRemoteID(user.ID)
		}
		p.rememberPeer(&peerInfo{
			remoteID: userRemoteID(user.ID),
			kind:     kindUser,
			id:       user.ID,
			title:    title,
			username: user.Username,
			phone:    user.Phone,
			peer:     &tg.InputPeerUser{UserID: user.ID, AccessHash: user.AccessHash},
			isBot:    user.Bot,
			isSelf:   user.Self,
		})
	}
	for _, channel := range e.Channels {
		if channel == nil {
			continue
		}
		p.rememberPeer(&peerInfo{
			remoteID:    channelRemoteID(channel.ID),
			kind:        kindChannel,
			id:          channel.ID,
			title:       channel.Title,
			username:    channel.Username,
			channelType: channelTypeFor(channel),
			peer:        &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash},
		})
	}
	for _, chat := range e.Chats {
		if chat == nil {
			continue
		}
		p.rememberPeer(&peerInfo{
			remoteID: groupRemoteID(chat.ID),
			kind:     kindGroup,
			id:       chat.ID,
			title:    chat.Title,
			peer:     &tg.InputPeerChat{ChatID: chat.ID},
		})
	}
}

// handleMessage convierte un mensaje MTProto en un evento para el core.
func (p *TelegramPlugin) handleMessage(e *tg.Entities, m tg.MessageClass) {
	if service, ok := m.(*tg.MessageService); ok && service != nil {
		if call, ok := service.Action.(*tg.MessageActionPhoneCall); ok && call != nil {
			p.emitCallEvent(service, call)
			return
		}
		// Crear o editar un tema no llega como mensaje normal: dispara un resync del foro.
		p.handleServiceMessage(service)
		return
	}
	msg, ok := m.(*tg.Message)
	if !ok || msg == nil {
		return
	}

	p.rememberEntities(e)

	remoteID, kind, _ := remoteIDForPeer(msg.PeerID)
	if remoteID == "" {
		return
	}
	event := p.messageEvent(msg, remoteID, kind)
	if event == nil {
		return
	}
	p.emit(event)
}

// messageEvent arma el evento de un mensaje con el contrato que ya usa el core.
func (p *TelegramPlugin) messageEvent(msg *tg.Message, remoteID string, kind peerKind) *conduitv1.PluginEvent {
	body := msg.Message
	media, _ := describeIncomingMedia(msg)
	var pollProto *conduitv1.ProtoPoll
	if pollMedia, ok := msg.Media.(*tg.MessageMediaPoll); ok && pollMedia != nil {
		pollProto = parseTelegramPoll(pollMedia)
		if pollProto != nil {
			p.cachePoll(strconv.Itoa(msg.ID), pollProto)
		}
		if strings.TrimSpace(body) == "" && pollProto != nil {
			body = pollProto.Question
		}
	}

	var locProto *conduitv1.ProtoLocation
	var contactProto *conduitv1.ProtoSharedContact

	if geo, ok := msg.Media.(*tg.MessageMediaGeo); ok && geo != nil {
		if pt, ok := geo.Geo.(*tg.GeoPoint); ok && pt != nil {
			locProto = &conduitv1.ProtoLocation{
				Latitude:  pt.Lat,
				Longitude: pt.Long,
			}
			if strings.TrimSpace(body) == "" {
				body = fmt.Sprintf("Ubicación: %.6f, %.6f", pt.Lat, pt.Long)
			}
		}
	} else if venue, ok := msg.Media.(*tg.MessageMediaVenue); ok && venue != nil {
		var lat, long float64
		if pt, ok := venue.Geo.(*tg.GeoPoint); ok && pt != nil {
			lat = pt.Lat
			long = pt.Long
		}
		locProto = &conduitv1.ProtoLocation{
			Latitude:  lat,
			Longitude: long,
			Title:     venue.Title,
			Address:   venue.Address,
		}
		if strings.TrimSpace(body) == "" {
			body = venue.Title
		}
	} else if contact, ok := msg.Media.(*tg.MessageMediaContact); ok && contact != nil {
		name := strings.TrimSpace(contact.FirstName + " " + contact.LastName)
		if name == "" {
			name = contact.PhoneNumber
		}
		contactProto = &conduitv1.ProtoSharedContact{
			DisplayName: name,
			PhoneNumber: contact.PhoneNumber,
			Vcard:       contact.Vcard,
		}
		if strings.TrimSpace(body) == "" {
			body = name
		}
	}

	if strings.TrimSpace(body) == "" && !media.found() && pollProto == nil && locProto == nil && contactProto == nil {
		return nil
	}

	eventType := "message.received"
	senderName := ""
	if msg.Out {
		eventType = "message.sent"
		senderName = "me"
	} else if sender, _, senderID := remoteIDForPeer(msg.FromID); sender != "" {
		senderName = p.senderDisplayName(sender, senderID)
	}

	targetRemoteID := remoteID
	topicID := 0
	if _, tid, isTopic := parseTopicRemoteID(remoteID); isTopic {
		topicID = tid
	} else if peer := p.lookupPeer(remoteID); peer != nil && peer.channelType == "forum" {
		if header, ok := msg.ReplyTo.(*tg.MessageReplyHeader); ok && header != nil {
			if header.ReplyToTopID > 0 {
				topicID = header.ReplyToTopID
			} else if header.ForumTopic && header.ReplyToMsgID > 0 {
				topicID = header.ReplyToMsgID
			}
		}
		if topicID == 0 {
			// Todo foro tiene el tema General (1): un mensaje sin tema resoluble
			// va ahí, nunca a un canal con el nombre del grupo.
			topicID = 1
		}
		if topicID > 0 {
			targetRemoteID = topicRemoteID(remoteID, topicID)
		}
	}

	event := &conduitv1.PluginEvent{
		EventType:       eventType,
		RemoteMessageId: strconv.Itoa(msg.ID),
		RemoteSenderId:  targetRemoteID,
		SenderName:      senderName,
		Body:            body,
		SentAtUnix:      int64(msg.Date),
		ChatJid:         targetRemoteID,
		ContentType:     "text",
	}
	if entities, ok := msg.GetEntities(); ok {
		event.TextEntities = telegramEntitiesToProto(entities, body)
	}
	if msg.GroupedID != 0 {
		event.AlbumId = strconv.FormatInt(msg.GroupedID, 10)
	}
	if msg.TTLPeriod > 0 {
		event.ExpiresAtUnix = int64(msg.Date) + int64(msg.TTLPeriod)
	}
	if media.hasSpoiler {
		event.HasSpoiler = true
	}

	if pollProto != nil {
		event.ContentType = "poll"
		event.Poll = pollProto
	} else if locProto != nil {
		event.ContentType = "location"
		event.Location = locProto
	} else if contactProto != nil {
		event.ContentType = "contact"
		event.SharedContact = contactProto
	}

	if msg.EditDate != 0 {
		event.IsEdited = true
		event.EditedAtUnix = int64(msg.EditDate)
	}
	if msg.Pinned {
		event.IsPinned = true
	}

	if header, ok := msg.ReplyTo.(*tg.MessageReplyHeader); ok && header != nil && header.ReplyToMsgID != 0 {
		if topicID == 0 || header.ReplyToMsgID != topicID {
			event.ReplyToRemoteId = strconv.Itoa(header.ReplyToMsgID)
		}
	}

	if buttonRows := parseTelegramReplyMarkup(msg.ReplyMarkup); len(buttonRows) > 0 {
		event.ButtonRows = buttonRows
	}

	if media.found() {
		event.ContentType = media.contentType
		event.Attachments = []*conduitv1.ProtoAttachment{
			// No se descarga al recibir: el archivo se baja a demanda con remote_ref.
			{
				Id:              fmt.Sprintf("att-%d", msg.ID),
				FileName:        media.fileName,
				MimeType:        media.mimeType,
				FileSize:        media.size,
				DownloadStatus:  downloadStatusRemoteOnly,
				RemoteRef:       encodeMediaRef(remoteID, msg.ID),
				Width:           int32(media.width),
				Height:          int32(media.height),
				DurationSeconds: int32(media.durationSeconds),
				Waveform:        intsToInt32(media.waveform),
				IsVoice:         media.isVoice,
				IsAnimated:      media.isAnimated,
				HasSpoiler:      media.hasSpoiler,
				AlbumId:         event.GetAlbumId(),
				ExpiresAtUnix:   event.GetExpiresAtUnix(),
			},
		}
	}

	if kind == kindUser {
		// El teléfono permite unir este chat con la misma persona en otra cuenta.
		if info := p.lookupPeer(remoteID); info != nil {
			event.IdentityPhone = info.phone
		}
	} else {
		p.applyServerIdentity(event, remoteID, topicID)
		if sender, _, _ := remoteIDForPeer(msg.FromID); sender != "" {
			event.ParticipantId = sender
		}
	}

	return event
}

// applyServerIdentity completa ServerId/ServerName/ChannelName/ChannelType de un chat grupal o canal.
func (p *TelegramPlugin) applyServerIdentity(event *conduitv1.PluginEvent, remoteID string, topicID int) {
	info := p.lookupPeer(remoteID)
	title := ""
	channelType := "group"
	if info != nil {
		title = info.title
		if info.channelType != "" {
			channelType = info.channelType
		}
	}
	event.ServerId = remoteID
	event.ServerName = title

	if topicID > 0 {
		event.ParentChannelId = remoteID
		event.ChannelType = "forum"

		topicRemoteID := topicRemoteID(remoteID, topicID)
		topicTitle := ""
		// lookupPeer resuelve temas no registrados con el título del grupo, así
		// que solo se confía en el título de un tema registrado explícitamente.
		switch {
		case p.hasRegisteredPeer(topicRemoteID):
			if tInfo := p.lookupPeer(topicRemoteID); tInfo != nil {
				topicTitle = tInfo.title
			}
		case topicID == 1:
			topicTitle = "General"
		}
		// Un tema sin nombre conocido no se publica con un nombre inventado: el
		// core completa el título cuando lo reciba y mientras tanto no debe
		// confundirlo con el nombre del grupo.
		event.ChannelName = topicTitle

		if info != nil && !p.hasRegisteredPeer(topicRemoteID) && topicID == 1 {
			p.rememberPeer(&peerInfo{
				remoteID:    topicRemoteID,
				kind:        kindChannel,
				id:          int64(topicID),
				title:       topicTitle,
				channelType: "forum",
				peer:        info.peer,
				topicID:     topicID,
			})
		}
	} else {
		event.ChannelName = title
		event.ChannelType = channelType
	}
}

// senderDisplayName busca el nombre visible del remitente en el registro de chats.
func (p *TelegramPlugin) senderDisplayName(remoteID string, senderID int64) string {
	if info := p.lookupPeer(remoteID); info != nil && info.title != "" {
		return info.title
	}
	return remoteID
}

// extractMessageID saca el id remoto del resultado de un envío.
func extractMessageID(updates tg.UpdatesClass) string {
	switch u := updates.(type) {
	case *tg.Updates:
		for _, update := range u.Updates {
			if id, ok := update.(*tg.UpdateMessageID); ok && id.ID != 0 {
				return strconv.Itoa(id.ID)
			}
		}
	case *tg.UpdateShortSentMessage:
		return strconv.Itoa(u.ID)
	}
	return ""
}

// inputReplyTo construye el encabezado de respuesta o hilo según si el destino es un tema.
func inputReplyTo(topicID, replyToMsgID int) tg.InputReplyToClass {
	if topicID > 0 {
		if replyToMsgID > 0 && replyToMsgID != topicID {
			return &tg.InputReplyToMessage{
				ReplyToMsgID: replyToMsgID,
				TopMsgID:     topicID,
			}
		}
		return &tg.InputReplyToMessage{
			ReplyToMsgID: topicID,
		}
	}
	if replyToMsgID > 0 {
		return &tg.InputReplyToMessage{
			ReplyToMsgID: replyToMsgID,
		}
	}
	return nil
}

// sendMessage envía texto a un chat registrado y devuelve el id remoto.
func (p *TelegramPlugin) sendMessage(ctx context.Context, client *telegram.Client, peer *peerInfo, body string, replyToMsgID int, silent bool, scheduleAt int64) (string, error) {
	randomID := rand.Int63()

	plainText, entities := parseMarkdownEntities(body)
	req := &tg.MessagesSendMessageRequest{
		Peer:     peer.peer,
		Message:  plainText,
		RandomID: randomID,
		Silent:   silent,
	}
	if scheduleAt > 0 {
		req.SetScheduleDate(int(scheduleAt))
	}
	if len(entities) > 0 {
		req.Entities = entities
	}
	if replyTo := inputReplyTo(peer.topicID, replyToMsgID); replyTo != nil {
		req.ReplyTo = replyTo
	}

	updates, err := client.API().MessagesSendMessage(ctx, req)
	if err != nil {
		return "", err
	}

	remoteID := extractMessageID(updates)
	if remoteID == "" {
		remoteID = strconv.FormatInt(randomID, 10)
	}
	return remoteID, nil
}

// handleReactionUpdate traduce una actualización de reacciones al stream del core.
func (p *TelegramPlugin) handleReactionUpdate(ur *tg.UpdateMessageReactions) {
	if ur == nil {
		return
	}
	remoteID, _, _ := remoteIDForPeer(ur.Peer)
	if remoteID == "" {
		return
	}

	for _, rc := range ur.Reactions.Results {
		if emoji := reactionToEmoji(rc.Reaction); emoji != "" {
			p.emit(&conduitv1.PluginEvent{
				EventType:       "message.reaction",
				RemoteMessageId: strconv.Itoa(ur.MsgID),
				RemoteSenderId:  remoteID,
				ChatJid:         remoteID,
				ReactionEmoji:   emoji,
			})
		}
	}
}

func reactionToEmoji(rc tg.ReactionClass) string {
	switch r := rc.(type) {
	case *tg.ReactionEmoji:
		if r != nil {
			return r.Emoticon
		}
	case *tg.ReactionCustomEmoji:
		if r != nil && r.DocumentID != 0 {
			return "custom:" + strconv.FormatInt(r.DocumentID, 10)
		}
	}
	return ""
}

// parseTelegramPoll convierte un MessageMediaPoll de Telegram a ProtoPoll unificado.
func parseTelegramPoll(m *tg.MessageMediaPoll) *conduitv1.ProtoPoll {
	if m == nil {
		return nil
	}
	poll := m.Poll
	results := m.Results

	resMap := make(map[string]tg.PollAnswerVoters)
	for _, r := range results.Results {
		resMap[string(r.Option)] = r
	}

	selectableCount := int32(1)
	if poll.MultipleChoice {
		selectableCount = int32(len(poll.Answers))
	}

	var options []*conduitv1.ProtoPollOption
	for idx, ansClass := range poll.Answers {
		ans, ok := ansClass.(*tg.PollAnswer)
		if !ok || ans == nil {
			continue
		}
		optID := strconv.Itoa(idx)
		voteCount := int32(0)
		chosen := false
		if r, ok := resMap[string(ans.Option)]; ok {
			voteCount = int32(r.Voters)
			chosen = r.Chosen
		}
		options = append(options, &conduitv1.ProtoPollOption{
			Id:        optID,
			Text:      ans.Text.Text,
			VoteCount: voteCount,
			Chosen:    chosen,
			RawId:     ans.Option,
		})
	}

	return &conduitv1.ProtoPoll{
		Question:              poll.Question.Text,
		Options:               options,
		SelectableCount:       selectableCount,
		IsClosed:              poll.Closed,
		TotalVotes:            int32(results.TotalVoters),
		IsQuiz:                poll.Quiz,
		PollId:                strconv.FormatInt(poll.ID, 10),
		IsAnonymous:           !poll.PublicVoters,
		AllowMultiple:         poll.MultipleChoice,
		AllowRetract:          !poll.RevotingDisabled,
		HideResultsUntilClose: poll.HideResultsUntilClose,
		ShuffleOptions:        poll.ShuffleAnswers,
		CloseAtUnix:           int64(poll.CloseDate),
		CreatorIsMe:           poll.Creator,
	}
}

// handlePollUpdate traduce una actualización de encuesta al stream del core.
func (p *TelegramPlugin) handlePollUpdate(u *tg.UpdateMessagePoll) {
	if u == nil {
		return
	}
	pollID := strconv.FormatInt(u.PollID, 10)
	msgID := strconv.Itoa(u.MsgID)
	if u.MsgID == 0 {
		msgID = pollID
	}
	hasPoll := u.Poll.ID != 0
	var poll *conduitv1.ProtoPoll
	if hasPoll {
		poll = parseTelegramPoll(&tg.MessageMediaPoll{Poll: u.Poll, Results: u.Results})
	} else if cached := p.lookupPoll(msgID, pollID); cached != nil {
		// Telegram omite u.Poll en algunas actualizaciones: se completa con la caché
		// (pregunta y opciones) y sólo se actualizan los resultados.
		poll = clonePoll(cached)
	}
	if poll == nil {
		return
	}
	if poll.PollId == "" {
		poll.PollId = pollID
	}
	// Aplicar resultados sobre las opciones conocidas.
	if hasPoll {
		poll.IsClosed = u.Poll.Closed
	}
	resMap := make(map[string]tg.PollAnswerVoters, len(u.Results.Results))
	for _, r := range u.Results.Results {
		resMap[string(r.Option)] = r
	}
	total := int32(0)
	for _, opt := range poll.Options {
		raw := string(opt.GetRawId())
		if raw == "" {
			raw = opt.GetId()
		}
		if r, ok := resMap[raw]; ok {
			opt.VoteCount = int32(r.Voters)
			opt.Chosen = r.Chosen
		}
		total += opt.VoteCount
	}
	poll.TotalVotes = int32(u.Results.TotalVoters)
	if poll.TotalVotes == 0 {
		poll.TotalVotes = total
	}
	p.cachePoll(msgID, poll)
	event := &conduitv1.PluginEvent{
		EventType:       "message.poll_update",
		RemoteMessageId: msgID,
		Poll:            poll,
	}
	if u.Peer != nil {
		if remoteID, _, _ := remoteIDForPeer(u.Peer); remoteID != "" {
			event.ChatJid = remoteID
			event.RemoteSenderId = remoteID
		}
	}
	p.emit(event)
}

// handleEditMessage procesa un mensaje editado en Telegram y lo emite como message.edited.
func (p *TelegramPlugin) handleEditMessage(e *tg.Entities, m tg.MessageClass) {
	msg, ok := m.(*tg.Message)
	if !ok || msg == nil {
		return
	}
	p.rememberEntities(e)
	remoteID, kind, _ := remoteIDForPeer(msg.PeerID)
	if remoteID == "" {
		return
	}
	event := p.messageEvent(msg, remoteID, kind)
	if event != nil {
		event.EventType = "message.edited"
		p.emit(event)
	}
}

// handleDeleteMessages procesa IDs de mensajes eliminados en Telegram y los emite como message.deleted.
func (p *TelegramPlugin) handleDeleteMessages(msgIDs []int) {
	for _, id := range msgIDs {
		p.emit(&conduitv1.PluginEvent{
			EventType:       "message.deleted",
			RemoteMessageId: strconv.Itoa(id),
		})
	}
}

// handleDeleteChannelMessages procesa IDs de mensajes eliminados en canales/supergrupos de Telegram con contexto de chat.
func (p *TelegramPlugin) handleDeleteChannelMessages(channelID int64, msgIDs []int) {
	remoteID := channelRemoteID(channelID)
	for _, id := range msgIDs {
		p.emit(&conduitv1.PluginEvent{
			EventType:       "message.deleted",
			RemoteMessageId: strconv.Itoa(id),
			RemoteSenderId:  remoteID,
			ChatJid:         remoteID,
		})
	}
}

// parseTelegramReplyMarkup convierte ReplyInlineMarkup o ReplyKeyboardMarkup de Telegram a ProtoButtonRow.
func parseTelegramReplyMarkup(rm tg.ReplyMarkupClass) []*conduitv1.ProtoButtonRow {
	if rm == nil {
		return nil
	}
	var result []*conduitv1.ProtoButtonRow

	switch markup := rm.(type) {
	case *tg.ReplyInlineMarkup:
		for _, row := range markup.Rows {
			var btns []*conduitv1.ProtoButton
			for _, btn := range row.Buttons {
				b := &conduitv1.ProtoButton{
					Text: btn.Text,
					Type: "callback",
				}
				switch t := btn.Type.(type) {
				case *tg.InlineButtonTypeCallback:
					b.Id = string(t.Data)
					b.Type = "callback"
				case *tg.InlineButtonTypeURL:
					b.Id = t.URL
					b.Url = t.URL
					b.Type = "url"
				case *tg.InlineButtonTypeWebView:
					b.Id = t.URL
					b.Url = t.URL
					b.Type = "url"
				case *tg.InlineButtonTypeSwitchInline:
					b.Id = t.Query
					b.Type = "quick_reply"
				default:
					b.Id = btn.Text
				}
				btns = append(btns, b)
			}
			if len(btns) > 0 {
				result = append(result, &conduitv1.ProtoButtonRow{Buttons: btns})
			}
		}
	case *tg.ReplyKeyboardMarkup:
		for _, row := range markup.Rows {
			var btns []*conduitv1.ProtoButton
			for _, btn := range row.Buttons {
				if btn.Text != "" {
					btns = append(btns, &conduitv1.ProtoButton{
						Id:   btn.Text,
						Text: btn.Text,
						Type: "quick_reply",
					})
				}
			}
			if len(btns) > 0 {
				result = append(result, &conduitv1.ProtoButtonRow{Buttons: btns})
			}
		}
	}

	return result
}

// historyOffsetID traduce el cursor remoto al offset_id de messages.getHistory.
// Un cursor vacío o inválido significa "última página".
func historyOffsetID(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// syncHistory publica una página de mensajes de un chat.
// offsetID = 0 trae la última página; con offsetID trae la anterior a ese mensaje.
func (p *TelegramPlugin) syncHistory(ctx context.Context, client *telegram.Client, peer *peerInfo, limit, offsetID int) error {
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	var res tg.MessagesMessagesClass
	var err error

	if peer.topicID > 0 {
		res, err = client.API().MessagesGetReplies(ctx, &tg.MessagesGetRepliesRequest{
			Peer:     peer.peer,
			MsgID:    peer.topicID,
			Limit:    limit,
			OffsetID: offsetID,
		})
	} else {
		res, err = client.API().MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
			Peer:     peer.peer,
			Limit:    limit,
			OffsetID: offsetID,
		})
	}
	if err != nil {
		return err
	}

	p.rememberHistoryEntities(res)
	var messages []tg.MessageClass
	switch h := res.(type) {
	case *tg.MessagesMessages:
		messages = h.Messages
	case *tg.MessagesMessagesSlice:
		messages = h.Messages
	case *tg.MessagesChannelMessages:
		messages = h.Messages
	}

	for _, mc := range messages {
		msg, ok := mc.(*tg.Message)
		if !ok || msg == nil {
			continue
		}
		if event := p.messageEvent(msg, peer.remoteID, peer.kind); event != nil {
			p.emit(event)
		}
	}
	return nil
}

// rememberHistoryEntities guarda usuarios y chats que acompañan al historial: sin
// esto los remitentes de mensajes históricos quedan como "u<id>" sin nombre ni peer.
func (p *TelegramPlugin) rememberHistoryEntities(res tg.MessagesMessagesClass) {
	entities := &tg.Entities{
		Users:    map[int64]*tg.User{},
		Chats:    map[int64]*tg.Chat{},
		Channels: map[int64]*tg.Channel{},
	}
	var users []tg.UserClass
	var chats []tg.ChatClass
	switch h := res.(type) {
	case *tg.MessagesMessages:
		users, chats = h.Users, h.Chats
	case *tg.MessagesMessagesSlice:
		users, chats = h.Users, h.Chats
	case *tg.MessagesChannelMessages:
		users, chats = h.Users, h.Chats
	}
	for _, u := range users {
		switch v := u.(type) {
		case *tg.User:
			if v != nil {
				entities.Users[v.ID] = v
			}
		case *tg.UserEmpty:
			if v != nil {
				entities.Users[v.ID] = &tg.User{ID: v.ID}
			}
		}
	}
	for _, c := range chats {
		switch v := c.(type) {
		case *tg.Chat:
			if v != nil {
				entities.Chats[v.ID] = v
			}
		case *tg.ChatForbidden:
			if v != nil {
				entities.Chats[v.ID] = &tg.Chat{ID: v.ID, Title: v.Title}
			}
		case *tg.Channel:
			if v != nil {
				entities.Channels[v.ID] = v
			}
		case *tg.ChannelForbidden:
			if v != nil {
				entities.Channels[v.ID] = &tg.Channel{ID: v.ID, Title: v.Title, AccessHash: v.AccessHash}
			}
		}
	}
	p.rememberEntities(entities)
}

// emitCallEvent traduce una MessageActionPhoneCall a un evento call.event.
func (p *TelegramPlugin) emitCallEvent(service *tg.MessageService, call *tg.MessageActionPhoneCall) {
	remoteID, kind, _ := remoteIDForPeer(service.PeerID)
	if remoteID == "" {
		return
	}
	state := "ended"
	if call.Duration == 0 {
		state = "missed"
	}
	summary := telegramCallSummary(state, int32(call.Duration), call.Video)
	senderID := ""
	if service.FromID != nil {
		switch from := service.FromID.(type) {
		case *tg.PeerUser:
			senderID = strconv.FormatInt(from.UserID, 10)
		case *tg.PeerChannel:
			senderID = remoteIDForChannel(from.ChannelID)
		}
	}
	channelType := "dm"
	if kind == kindGroup || kind == kindChannel {
		channelType = "group"
	}
	p.emit(&conduitv1.PluginEvent{
		EventType:           "call.event",
		RemoteMessageId:     "call-" + strconv.Itoa(service.ID),
		RemoteSenderId:      senderID,
		SenderName:          "contact",
		Body:                summary,
		SentAtUnix:          int64(service.Date),
		ChatJid:             remoteID,
		ChannelName:         p.peerTitle(remoteID),
		ChannelType:         channelType,
		CallEventState:      state,
		CallDurationSeconds: int32(call.Duration),
		CallEventVideo:      call.Video,
	})
}

func (p *TelegramPlugin) peerTitle(remoteID string) string {
	if peer := p.lookupPeer(remoteID); peer != nil {
		return peer.title
	}
	return ""
}
