package main

import (
	"context"
	"errors"
	"testing"

	"github.com/gotd/td/tg"
)

type fakeDeleteAPI struct {
	messagesCalls int
	channelsCalls int
	lastChannels  *tg.ChannelsDeleteMessagesRequest
	lastMessages  *tg.MessagesDeleteMessagesRequest
}

func (f *fakeDeleteAPI) MessagesDeleteMessages(_ context.Context, req *tg.MessagesDeleteMessagesRequest) (*tg.MessagesAffectedMessages, error) {
	f.messagesCalls++
	f.lastMessages = req
	return &tg.MessagesAffectedMessages{}, nil
}

func (f *fakeDeleteAPI) ChannelsDeleteMessages(_ context.Context, req *tg.ChannelsDeleteMessagesRequest) (*tg.MessagesAffectedMessages, error) {
	f.channelsCalls++
	f.lastChannels = req
	return &tg.MessagesAffectedMessages{}, nil
}

// B3: en canales y supergrupos el borrado usa channels.deleteMessages.
func TestDeleteMessageUsesChannelsDeleteForChannels(t *testing.T) {
	api := &fakeDeleteAPI{}
	peer := &peerInfo{kind: kindChannel, peer: &tg.InputPeerChannel{ChannelID: 123, AccessHash: 9}}

	if err := deleteMessageWithAPI(context.Background(), api, peer, 42); err != nil {
		t.Fatalf("deleteMessageWithAPI: %v", err)
	}
	if api.channelsCalls != 1 || api.messagesCalls != 0 {
		t.Fatalf("channels=%d messages=%d, se esperaba sólo channels", api.channelsCalls, api.messagesCalls)
	}
	if len(api.lastChannels.ID) != 1 || api.lastChannels.ID[0] != 42 {
		t.Fatalf("ids enviados = %v", api.lastChannels.ID)
	}
}

// B3: en chats básicos y DMs sigue usando messages.deleteMessages.
func TestDeleteMessageUsesMessagesDeleteForBasicChats(t *testing.T) {
	for _, peer := range []*peerInfo{
		{kind: kindGroup, peer: &tg.InputPeerChat{ChatID: 55}},
		{kind: kindUser, peer: &tg.InputPeerUser{UserID: 77, AccessHash: 3}},
	} {
		api := &fakeDeleteAPI{}
		if err := deleteMessageWithAPI(context.Background(), api, peer, 42); err != nil {
			t.Fatalf("deleteMessageWithAPI: %v", err)
		}
		if api.messagesCalls != 1 || api.channelsCalls != 0 {
			t.Fatalf("peer %+v: messages=%d channels=%d", peer, api.messagesCalls, api.channelsCalls)
		}
		if api.lastMessages == nil || !api.lastMessages.Revoke {
			t.Fatalf("se esperaba revoke=true en messages.deleteMessages")
		}
	}
}

type fakeClickAPI struct {
	callbackErr  error
	callbackResp *tg.MessagesBotCallbackAnswer
	sentTexts    []string
	sendErr      error
}

func (f *fakeClickAPI) MessagesGetBotCallbackAnswer(_ context.Context, _ *tg.MessagesGetBotCallbackAnswerRequest) (*tg.MessagesBotCallbackAnswer, error) {
	if f.callbackErr != nil {
		return nil, f.callbackErr
	}
	if f.callbackResp == nil {
		return &tg.MessagesBotCallbackAnswer{}, nil
	}
	return f.callbackResp, nil
}

func (f *fakeClickAPI) MessagesSendMessage(_ context.Context, req *tg.MessagesSendMessageRequest) (tg.UpdatesClass, error) {
	f.sentTexts = append(f.sentTexts, req.Message)
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	return &tg.Updates{}, nil
}

// B12: un botón quick_reply (ReplyKeyboardMarkup) no tiene callback: se envía su texto.
func TestClickButtonQuickReplyFallsBackToSendingText(t *testing.T) {
	api := &fakeClickAPI{callbackErr: errors.New("BUTTON_TYPE_INVALID")}
	peer := &peerInfo{kind: kindUser, peer: &tg.InputPeerUser{UserID: 77, AccessHash: 3}}

	res, err := clickButtonWithAPI(context.Background(), api, peer, 42, "✅ Sí", "✅ Sí")
	if err != nil {
		t.Fatalf("clickButtonWithAPI: %v", err)
	}
	if res == nil {
		t.Fatal("se esperaba respuesta no nil")
	}
	if len(api.sentTexts) != 1 || api.sentTexts[0] != "✅ Sí" {
		t.Fatalf("textos enviados = %v", api.sentTexts)
	}
}

// B12: un botón inline responde por callback y no envía mensaje.
func TestClickButtonInlineCallbackDoesNotSendMessage(t *testing.T) {
	api := &fakeClickAPI{callbackResp: &tg.MessagesBotCallbackAnswer{Message: "ok"}}
	peer := &peerInfo{kind: kindUser, peer: &tg.InputPeerUser{UserID: 77, AccessHash: 3}}

	res, err := clickButtonWithAPI(context.Background(), api, peer, 42, "data-1", "Botón")
	if err != nil {
		t.Fatalf("clickButtonWithAPI: %v", err)
	}
	if res.Message != "ok" {
		t.Fatalf("respuesta = %+v", res)
	}
	if len(api.sentTexts) != 0 {
		t.Fatalf("no debía enviarse mensaje, enviados=%v", api.sentTexts)
	}
}

// B12: si el callback falla en un botón inline (texto != id) el error se propaga.
func TestClickButtonInlineFailurePropagatesError(t *testing.T) {
	api := &fakeClickAPI{callbackErr: errors.New("MESSAGE_ID_INVALID")}
	peer := &peerInfo{kind: kindUser, peer: &tg.InputPeerUser{UserID: 77, AccessHash: 3}}

	if _, err := clickButtonWithAPI(context.Background(), api, peer, 42, "data-1", "Botón"); err == nil {
		t.Fatal("se esperaba error")
	}
	if len(api.sentTexts) != 0 {
		t.Fatalf("no debía enviarse mensaje, enviados=%v", api.sentTexts)
	}
}
