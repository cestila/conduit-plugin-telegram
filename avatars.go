package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	dir := filepath.Join(home, ".local", "share", "conduit", "telegram", "avatars")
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
