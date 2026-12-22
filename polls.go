package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/tg"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// pollStorePath es el archivo donde se persiste PollID → Poll de la cuenta:
// Telegram omite u.Poll en algunas actualizaciones de voto y sin esta caché las
// encuestas se corrompían (pregunta y opciones vacías) o se perdían al reiniciar.
func (p *TelegramPlugin) pollStorePath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	dir := filepath.Join(home, ".local", "share", "conduit", "telegram")
	_ = os.MkdirAll(dir, 0o700)
	name := sanitizeAccountName(p.accountID)
	return filepath.Join(dir, "polls-"+name+".json")
}

// loadPollStore carga la caché persistente de encuestas al conectar.
func (p *TelegramPlugin) loadPollStore() {
	data, err := os.ReadFile(p.pollStorePath())
	if err != nil || len(data) == 0 {
		return
	}
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return
	}
	p.mu.Lock()
	if p.pollCache == nil {
		p.pollCache = make(map[string]*conduitv1.ProtoPoll)
	}
	for key, value := range raw {
		poll := &conduitv1.ProtoPoll{}
		if err := protojsonUnmarshal(value, poll); err == nil {
			p.pollCache[key] = poll
		}
	}
	p.mu.Unlock()
}

// savePollStore persiste la caché de encuestas (mapa clave → ProtoPoll).
func (p *TelegramPlugin) savePollStore() {
	p.mu.RLock()
	cache := make(map[string]*conduitv1.ProtoPoll, len(p.pollCache))
	for k, v := range p.pollCache {
		cache[k] = v
	}
	p.mu.RUnlock()
	if len(cache) == 0 {
		return
	}
	out := map[string]json.RawMessage{}
	for key, poll := range cache {
		b, err := protojsonMarshal(poll)
		if err != nil {
			continue
		}
		out[key] = b
	}
	if data, err := json.Marshal(out); err == nil {
		_ = os.WriteFile(p.pollStorePath(), data, 0o600)
	}
}

// cachePoll guarda la encuesta por id de mensaje y por poll id, y la persiste.
func (p *TelegramPlugin) cachePoll(messageID string, poll *conduitv1.ProtoPoll) {
	if poll == nil {
		return
	}
	p.mu.Lock()
	if p.pollCache == nil {
		p.pollCache = make(map[string]*conduitv1.ProtoPoll)
	}
	if strings.TrimSpace(messageID) != "" {
		p.pollCache["msg:"+messageID] = poll
	}
	if strings.TrimSpace(poll.PollId) != "" {
		p.pollCache["poll:"+poll.PollId] = poll
	}
	p.mu.Unlock()
	p.savePollStore()
}

// lookupPoll busca la encuesta en la caché: primero por id de mensaje y luego por poll id.
func (p *TelegramPlugin) lookupPoll(messageID, pollID string) *conduitv1.ProtoPoll {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.pollCache == nil {
		return nil
	}
	if strings.TrimSpace(messageID) != "" {
		if poll := p.pollCache["msg:"+messageID]; poll != nil {
			return poll
		}
	}
	if strings.TrimSpace(pollID) != "" {
		if poll := p.pollCache["poll:"+pollID]; poll != nil {
			return poll
		}
	}
	return nil
}

// pollOptionBytes traduce los ids/textos seleccionados a los bytes crudos de
// opción que Telegram exige (ans.Option), usando la encuesta cacheada.
func (p *TelegramPlugin) pollOptionBytes(messageID string, selected []string) [][]byte {
	poll := p.lookupPoll(messageID, "")
	out := make([][]byte, 0, len(selected))
	for _, sel := range selected {
		raw := []byte(sel)
		if poll != nil {
			for _, opt := range poll.GetOptions() {
				if opt.GetId() == sel || opt.GetText() == sel {
					if len(opt.GetRawId()) > 0 {
						raw = opt.GetRawId()
					}
					break
				}
			}
		}
		out = append(out, raw)
	}
	return out
}

// buildInputMediaPoll reconstruye el InputMediaPoll necesario para crear o cerrar una encuesta.
func buildInputMediaPoll(poll *conduitv1.ProtoPoll, pollID int64, closed bool) *tg.InputMediaPoll {
	p := &tg.Poll{
		ID:                    pollID,
		Closed:                closed || poll.GetIsClosed(),
		PublicVoters:          !poll.GetIsAnonymous(),
		MultipleChoice:        poll.GetAllowMultiple() || poll.GetSelectableCount() > 1,
		Quiz:                  poll.GetIsQuiz(),
		RevotingDisabled:      !poll.GetAllowRetract(),
		ShuffleAnswers:        poll.GetShuffleOptions(),
		HideResultsUntilClose: poll.GetHideResultsUntilClose(),
		Question:              tg.TextWithEntities{Text: poll.GetQuestion()},
	}
	for i, opt := range poll.GetOptions() {
		raw := opt.GetRawId()
		if len(raw) == 0 {
			raw = []byte{byte(i)}
		}
		p.Answers = append(p.Answers, &tg.PollAnswer{
			Text:   tg.TextWithEntities{Text: opt.GetText()},
			Option: raw,
		})
	}
	if poll.GetCloseAtUnix() > 0 {
		p.CloseDate = int(poll.GetCloseAtUnix())
	}
	media := &tg.InputMediaPoll{Poll: *p, Solution: poll.GetExplanation()}
	for _, id := range poll.GetCorrectOptionIds() {
		if idx, err := strconv.Atoi(id); err == nil {
			media.CorrectAnswers = append(media.CorrectAnswers, idx)
		}
	}
	return media
}

// extractSentMessageID busca el id del mensaje enviado en la respuesta de Telegram.
func extractSentMessageID(updates tg.UpdatesClass) string {
	for _, inner := range innerUpdates(updates) {
		switch u := inner.(type) {
		case *tg.UpdateMessageID:
			if u.ID != 0 {
				return strconv.Itoa(u.ID)
			}
		case *tg.UpdateNewMessage:
			if m, ok := u.Message.(*tg.Message); ok && m != nil {
				return strconv.Itoa(m.ID)
			}
		case *tg.UpdateNewChannelMessage:
			if m, ok := u.Message.(*tg.Message); ok && m != nil {
				return strconv.Itoa(m.ID)
			}
		}
	}
	if short, ok := updates.(*tg.UpdateShortSentMessage); ok && short != nil {
		return strconv.Itoa(short.ID)
	}
	return ""
}

// SendPoll crea una encuesta o quiz con inputMediaPoll + messages.sendMedia.
func (p *TelegramPlugin) SendPoll(ctx context.Context, req *conduitv1.PluginSendPollRequest) (*conduitv1.PluginSendPollResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	peer := p.lookupPeer(req.GetRemoteChatId())
	if peer == nil {
		return &conduitv1.PluginSendPollResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	question := strings.TrimSpace(req.GetQuestion())
	options := make([]string, 0, len(req.GetOptions()))
	for _, o := range req.GetOptions() {
		if trimmed := strings.TrimSpace(o); trimmed != "" {
			options = append(options, trimmed)
		}
	}
	if question == "" || len(options) < 2 {
		return &conduitv1.PluginSendPollResponse{Success: false, ErrorMessage: "la encuesta necesita pregunta y al menos dos opciones"}, nil
	}
	selectable := int(req.GetSelectableCount())
	if selectable <= 0 {
		selectable = 1
	}
	if selectable > len(options) {
		selectable = len(options)
	}
	pollID := rand.Int63()
	protoPoll := &conduitv1.ProtoPoll{
		Question:              question,
		SelectableCount:       int32(selectable),
		PollId:                strconv.FormatInt(pollID, 10),
		IsAnonymous:           req.GetIsAnonymous(),
		AllowMultiple:         selectable > 1,
		AllowRetract:          req.GetAllowRetract(),
		ShuffleOptions:        req.GetShuffleOptions(),
		HideResultsUntilClose: req.GetHideResultsUntilClose(),
		IsQuiz:                req.GetIsQuiz(),
		CorrectOptionIds:      req.GetCorrectOptionIds(),
		Explanation:           req.GetExplanation(),
		CloseAtUnix:           req.GetCloseAtUnix(),
		CreatorIsMe:           true,
	}
	for i, opt := range options {
		protoPoll.Options = append(protoPoll.Options, &conduitv1.ProtoPollOption{
			Id:    strconv.Itoa(i),
			Text:  opt,
			RawId: []byte{byte(i)},
		})
	}
	media := buildInputMediaPoll(protoPoll, pollID, false)
	sent, err := client.API().MessagesSendMedia(ctx, &tg.MessagesSendMediaRequest{
		Peer:     peer.peer,
		Message:  strings.TrimSpace(req.GetTitle()),
		Media:    media,
		RandomID: rand.Int63(),
	})
	if err != nil {
		return &conduitv1.PluginSendPollResponse{Success: false, ErrorMessage: fmt.Sprintf("error enviando encuesta a Telegram: %v", err)}, nil
	}
	remoteID := extractSentMessageID(sent)
	if remoteID != "" {
		p.cachePoll(remoteID, protoPoll)
	}
	return &conduitv1.PluginSendPollResponse{Success: true, RemoteMessageId: remoteID, Poll: protoPoll}, nil
}

// ClosePoll cierra una encuesta editando el mensaje con la encuesta cerrada.
func (p *TelegramPlugin) ClosePoll(ctx context.Context, req *conduitv1.PluginClosePollRequest) (*conduitv1.PluginClosePollResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	peer := p.lookupPeer(req.GetRemoteChatId())
	if peer == nil {
		return &conduitv1.PluginClosePollResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	msgID, err := strconv.Atoi(req.GetRemoteMessageId())
	if err != nil || msgID <= 0 {
		return &conduitv1.PluginClosePollResponse{Success: false, ErrorMessage: fmt.Sprintf("remote_message_id inválido: %s", req.GetRemoteMessageId())}, nil
	}
	poll := p.lookupPoll(req.GetRemoteMessageId(), "")
	if poll == nil {
		return &conduitv1.PluginClosePollResponse{Success: false, ErrorMessage: "encuesta desconocida: no se registró al recibirla"}, nil
	}
	pollID, err := strconv.ParseInt(poll.GetPollId(), 10, 64)
	if err != nil {
		return &conduitv1.PluginClosePollResponse{Success: false, ErrorMessage: "identificador de encuesta inválido"}, nil
	}
	media := buildInputMediaPoll(poll, pollID, true)
	if _, err := client.API().MessagesEditMessage(ctx, &tg.MessagesEditMessageRequest{
		Peer:  peer.peer,
		ID:    msgID,
		Media: media,
	}); err != nil {
		return &conduitv1.PluginClosePollResponse{Success: false, ErrorMessage: fmt.Sprintf("error cerrando encuesta en Telegram: %v", err)}, nil
	}
	closed := clonePoll(poll)
	closed.IsClosed = true
	p.cachePoll(req.GetRemoteMessageId(), closed)
	return &conduitv1.PluginClosePollResponse{Success: true, Poll: closed}, nil
}

// GetPollVoters consulta messages.getPollVotes y traduce los votos a PollVoter.
func (p *TelegramPlugin) GetPollVoters(ctx context.Context, req *conduitv1.PluginGetPollVotersRequest) (*conduitv1.PluginGetPollVotersResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.Unavailable, "el plugin de Telegram no está conectado")
	}
	peer := p.lookupPeer(req.GetRemoteChatId())
	if peer == nil {
		return &conduitv1.PluginGetPollVotersResponse{Success: false, ErrorMessage: fmt.Sprintf("chat de Telegram desconocido: %s", req.GetRemoteChatId())}, nil
	}
	msgID, err := strconv.Atoi(req.GetRemoteMessageId())
	if err != nil || msgID <= 0 {
		return &conduitv1.PluginGetPollVotersResponse{Success: false, ErrorMessage: fmt.Sprintf("remote_message_id inválido: %s", req.GetRemoteMessageId())}, nil
	}
	limit := int(req.GetLimit())
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	request := &tg.MessagesGetPollVotesRequest{
		Peer:   peer.peer,
		ID:     msgID,
		Limit:  limit,
		Offset: strings.TrimSpace(req.GetOptionId()),
	}
	// El offset de paginación no viaja en el contrato: se pide el desplazamiento
	// desde el inicio recorriendo páginas cortas si hace falta.
	request.Offset = ""
	if sel := strings.TrimSpace(req.GetOptionId()); sel != "" {
		if raw := p.pollOptionBytes(req.GetRemoteMessageId(), []string{sel}); len(raw) > 0 {
			request.Option = raw[0]
		}
	}
	res, err := client.API().MessagesGetPollVotes(ctx, request)
	if err != nil {
		return &conduitv1.PluginGetPollVotersResponse{Success: false, ErrorMessage: fmt.Sprintf("error obteniendo votantes en Telegram: %v", err)}, nil
	}
	p.cacheUsers(res.Users)
	voters := pollVotersFromVotesList(res, p.lookupPeer)
	return &conduitv1.PluginGetPollVotersResponse{
		Success: true,
		Voters:  voters,
		HasMore: res.NextOffset != "",
	}, nil
}

// pollVotersFromVotesList traduce messages.votesList usando primero los usuarios
// y chats devueltos en la misma respuesta antes de caer a la caché de peers.
func pollVotersFromVotesList(res *tg.MessagesVotesList, lookupPeer func(string) *peerInfo) []*conduitv1.PollVoter {
	if res == nil {
		return nil
	}
	usersByRemoteID := make(map[string]string, len(res.Users))
	for _, uc := range res.Users {
		u, ok := uc.(*tg.User)
		if !ok || u == nil {
			continue
		}
		name := strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
		if name == "" && u.Username != "" {
			name = "@" + u.Username
		}
		if name == "" && u.Phone != "" {
			name = u.Phone
		}
		if name != "" {
			usersByRemoteID[userRemoteID(u.ID)] = name
		}
	}
	chatsByRemoteID := make(map[string]string, len(res.Chats))
	for _, cc := range res.Chats {
		switch ch := cc.(type) {
		case *tg.Chat:
			if ch != nil && strings.TrimSpace(ch.Title) != "" {
				chatsByRemoteID[groupRemoteID(ch.ID)] = strings.TrimSpace(ch.Title)
			}
		case *tg.Channel:
			if ch != nil && strings.TrimSpace(ch.Title) != "" {
				chatsByRemoteID[channelRemoteID(ch.ID)] = strings.TrimSpace(ch.Title)
			}
		}
	}
	resolveName := func(remoteID string) string {
		if name := usersByRemoteID[remoteID]; name != "" {
			return name
		}
		if name := chatsByRemoteID[remoteID]; name != "" {
			return name
		}
		if lookupPeer != nil {
			if info := lookupPeer(remoteID); info != nil && strings.TrimSpace(info.title) != "" {
				return strings.TrimSpace(info.title)
			}
		}
		return remoteID
	}
	var voters []*conduitv1.PollVoter
	for _, vc := range res.Votes {
		switch v := vc.(type) {
		case *tg.MessagePeerVote:
			remoteID, _, _ := remoteIDForPeer(v.Peer)
			voters = append(voters, &conduitv1.PollVoter{
				UserId:      remoteID,
				DisplayName: resolveName(remoteID),
				VotedAtUnix: int64(v.Date),
			})
		case *tg.MessagePeerVoteMultiple:
			remoteID, _, _ := remoteIDForPeer(v.Peer)
			voters = append(voters, &conduitv1.PollVoter{
				UserId:      remoteID,
				DisplayName: resolveName(remoteID),
				VotedAtUnix: int64(v.Date),
			})
		}
	}
	return voters
}

func clonePoll(poll *conduitv1.ProtoPoll) *conduitv1.ProtoPoll {
	if poll == nil {
		return nil
	}
	clone := proto.Clone(poll).(*conduitv1.ProtoPoll)
	return clone
}
