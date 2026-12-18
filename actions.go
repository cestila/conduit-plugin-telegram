package main

import (
	"context"
	"fmt"

	"github.com/gotd/td/tg"
)

// deleteAPI aísla las dos variantes de borrado de Telegram para poder probar
// cuál se usa según el tipo de chat.
type deleteAPI interface {
	MessagesDeleteMessages(ctx context.Context, req *tg.MessagesDeleteMessagesRequest) (*tg.MessagesAffectedMessages, error)
	ChannelsDeleteMessages(ctx context.Context, req *tg.ChannelsDeleteMessagesRequest) (*tg.MessagesAffectedMessages, error)
}

// deleteMessageWithAPI borra un mensaje: en canales y supergrupos (incluidos los
// foros) Telegram exige channels.deleteMessages; en chats básicos y DMs, messages.deleteMessages.
func deleteMessageWithAPI(ctx context.Context, api deleteAPI, peer *peerInfo, msgID int) error {
	if peer != nil {
		if channel, ok := inputChannelFor(peer); ok {
			_, err := api.ChannelsDeleteMessages(ctx, &tg.ChannelsDeleteMessagesRequest{
				Channel: channel,
				ID:      []int{msgID},
			})
			return err
		}
	}
	_, err := api.MessagesDeleteMessages(ctx, &tg.MessagesDeleteMessagesRequest{
		ID:     []int{msgID},
		Revoke: true,
	})
	return err
}

// clickAPI aísla el callback de botón y el envío de texto de teclado rápido.
type clickAPI interface {
	MessagesGetBotCallbackAnswer(ctx context.Context, req *tg.MessagesGetBotCallbackAnswerRequest) (*tg.MessagesBotCallbackAnswer, error)
	MessagesSendMessage(ctx context.Context, req *tg.MessagesSendMessageRequest) (tg.UpdatesClass, error)
}

// clickButtonWithAPI presiona un botón. Los botones inline responden por callback;
// los de teclado de respuesta rápida (quick_reply) no tienen callback: enviar su
// texto como mensaje es lo que hace Telegram Web.
func clickButtonWithAPI(ctx context.Context, api clickAPI, peer *peerInfo, msgID int, buttonID, buttonText string) (*tg.MessagesBotCallbackAnswer, error) {
	res, err := api.MessagesGetBotCallbackAnswer(ctx, &tg.MessagesGetBotCallbackAnswerRequest{
		Peer:  peer.peer,
		MsgID: msgID,
		Data:  []byte(buttonID),
	})
	if err == nil {
		return res, nil
	}
	text := buttonText
	if text == "" && buttonID != "" {
		text = buttonID
	}
	// Un teclado de respuesta rápida viaja como texto; sólo se usa cuando el botón
	// declara su texto y el id coincide con él (así se parsean en parseTelegramReplyMarkup).
	if buttonText == "" || buttonText != buttonID {
		return nil, err
	}
	if _, sendErr := api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
		Peer:    peer.peer,
		Message: text,
	}); sendErr != nil {
		return nil, fmt.Errorf("callback falló (%v) y el envío del botón rápido falló: %w", err, sendErr)
	}
	return &tg.MessagesBotCallbackAnswer{}, nil
}
