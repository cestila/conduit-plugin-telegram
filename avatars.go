package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gotd/td/tg"
)

// telegramAvatarDir es el directorio local donde se cachean las fotos de perfil
// de Telegram (la GUI convierte rutas absolutas a local-media://).
func telegramAvatarDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	dir := filepath.Join(home, ".local", "share", "conduit", "media", "avatars", "telegram")
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

// userAvatarFile es la ruta local de la foto de un usuario.
func userAvatarFile(userID int64) string {
	return filepath.Join(telegramAvatarDir(), fmt.Sprintf("u%d.jpg", userID))
}

// resolveUserAvatarURL devuelve la ruta local de la foto de perfil del usuario,
// descargándola la primera vez con users.getFullUser + upload.getFile. Vacío si
// el usuario no tiene foto o la descarga falla (best-effort).
func (p *TelegramPlugin) resolveUserAvatarURL(ctx context.Context, api *tg.Client, userID, accessHash int64) string {
	if userID == 0 {
		return ""
	}
	target := userAvatarFile(userID)
	if st, err := os.Stat(target); err == nil && st.Size() > 0 {
		return target
	}
	if api == nil {
		return ""
	}
	dir := telegramAvatarDir()
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	full, err := api.UsersGetFullUser(callCtx, &tg.InputUser{UserID: userID, AccessHash: accessHash})
	if err != nil || full == nil {
		return ""
	}
	photo, ok := full.FullUser.ProfilePhoto.(*tg.Photo)
	if !ok || photo == nil {
		return ""
	}
	bestType := ""
	bestArea := 0
	for _, s := range photo.Sizes {
		switch ps := s.(type) {
		case *tg.PhotoSize:
			if ps != nil && ps.W*ps.H > bestArea {
				bestArea = ps.W * ps.H
				bestType = ps.Type
			}
		case *tg.PhotoSizeProgressive:
			if ps != nil && ps.W*ps.H > bestArea {
				bestArea = ps.W * ps.H
				bestType = ps.Type
			}
		}
	}
	if bestType == "" {
		return ""
	}
	loc := &tg.InputPhotoFileLocation{
		ID:            photo.ID,
		AccessHash:    photo.AccessHash,
		FileReference: photo.FileReference,
		ThumbSize:     bestType,
	}
	if _, err := downloadToFile(callCtx, api, loc, dir, target); err != nil {
		return ""
	}
	return target
}

// chatAvatarFile es la ruta local de la foto de un grupo o canal.
func chatAvatarFile(remoteID string) string {
	safe := strings.NewReplacer(":", "_", "/", "_", "@", "_").Replace(remoteID)
	return filepath.Join(telegramAvatarDir(), "chat_"+safe+".jpg")
}

// resolveChatAvatarURL descarga y cachea la foto de un grupo o canal. Usa
// channels.getFullChannel / messages.getFullChat para obtener el PhotoID y
// upload.getFile vía InputPeerPhotoFileLocation (Big: true).
func (p *TelegramPlugin) resolveChatAvatarURL(ctx context.Context, api *tg.Client, info *peerInfo) string {
	if info == nil || info.peer == nil || info.remoteID == "" {
		return ""
	}
	target := chatAvatarFile(info.remoteID)
	if st, err := os.Stat(target); err == nil && st.Size() > 0 {
		return target
	}
	if api == nil {
		return ""
	}
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var photoID int64
	switch peer := info.peer.(type) {
	case *tg.InputPeerChannel:
		res, err := api.ChannelsGetFullChannel(callCtx, &tg.InputChannel{ChannelID: peer.ChannelID, AccessHash: peer.AccessHash})
		if err != nil || res == nil {
			return ""
		}
		if cf, ok := res.FullChat.(*tg.ChannelFull); ok && cf != nil {
			if photo, ok := cf.GetChatPhoto().(*tg.Photo); ok && photo != nil {
				photoID = photo.ID
			}
		}
	case *tg.InputPeerChat:
		res, err := api.MessagesGetFullChat(callCtx, peer.ChatID)
		if err != nil || res == nil {
			return ""
		}
		if cf, ok := res.FullChat.(*tg.ChatFull); ok && cf != nil {
			if ph, ok := cf.GetChatPhoto(); ok {
				if photo, ok := ph.(*tg.Photo); ok && photo != nil {
					photoID = photo.ID
				}
			}
		}
	}
	if photoID == 0 {
		return ""
	}
	loc := &tg.InputPeerPhotoFileLocation{Peer: info.peer, PhotoID: photoID, Big: true}
	if _, err := downloadToFile(callCtx, api, loc, telegramAvatarDir(), target); err != nil {
		return ""
	}
	return target
}
