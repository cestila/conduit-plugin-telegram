package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/tg"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ListStatuses lista las historias activas de Telegram en modo solo lectura.
func (p *TelegramPlugin) ListStatuses(ctx context.Context, req *conduitv1.PluginListStatusesRequest) (*conduitv1.PluginListStatusesResponse, error) {
	api, err := p.currentAPI()
	if err != nil {
		return nil, err
	}
	all, err := api.StoriesGetAllStories(ctx, &tg.StoriesGetAllStoriesRequest{})
	if err != nil {
		return &conduitv1.PluginListStatusesResponse{ErrorMessage: fmt.Sprintf("Telegram no devolvió historias: %v", err)}, nil
	}
	out := &conduitv1.PluginListStatusesResponse{}
	full, ok := all.(*tg.StoriesAllStories)
	if !ok || full == nil {
		return out, nil
	}
	for _, fullPeerStories := range full.PeerStories {
		remoteID := peerStoriesRemoteID(fullPeerStories.Peer)
		senderName := remoteID
		if peer := p.lookupPeer(remoteID); peer != nil && peer.title != "" {
			senderName = peer.title
		}
		for _, rawStory := range fullPeerStories.Stories {
			story, ok := rawStory.(*tg.StoryItem)
			if !ok || story == nil {
				continue
			}
			out.Statuses = append(out.Statuses, &conduitv1.StatusUpdate{
				Id:            "tg-story:" + remoteID + ":" + strconv.Itoa(story.ID),
				Provider:      "telegram",
				RemoteJid:     remoteID,
				SenderName:    senderName,
				Text:          strings.TrimSpace(story.Caption),
				ContentType:   storyMediaContentType(story.Media),
				PostedAtUnix:  int64(story.Date),
				ExpiresAtUnix: int64(story.ExpireDate),
				Viewed:        !story.Min,
			})
		}
	}
	return out, nil
}

func peerStoriesRemoteID(peer tg.PeerClass) string {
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

func storyMediaContentType(media tg.MessageMediaClass) string {
	switch media.(type) {
	case *tg.MessageMediaPhoto:
		return "image"
	case *tg.MessageMediaDocument:
		return "video"
	default:
		return "text"
	}
}

// SendEventRsvp informa que Telegram no tiene RSVP nativo para eventos.
func (p *TelegramPlugin) SendEventRsvp(ctx context.Context, req *conduitv1.PluginEventRsvpRequest) (*conduitv1.PluginEventRsvpResponse, error) {
	return &conduitv1.PluginEventRsvpResponse{
		Success:      false,
		ErrorMessage: "Telegram no soporta RSVP de eventos de grupo",
	}, nil
}

func telegramCallSummary(state string, duration int32, video bool) string {
	kind := "Llamada"
	if video {
		kind = "Videollamada"
	}
	if state == "missed" {
		return kind + " perdida"
	}
	if duration > 0 {
		return fmt.Sprintf("%s · %d s", kind, duration)
	}
	return kind
}

var _ = codes.InvalidArgument
var _ = status.Error
