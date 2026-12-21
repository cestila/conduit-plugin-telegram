package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gotd/td/tg"
)

// Regresión: los avatares de Telegram deben vivir dentro de ~/.local/share/conduit/media
// para que la allowlist local-media:// de Tauri los sirva.
func TestTelegramAvatarDirWithinMediaRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mediaRoot := filepath.Join(home, ".local", "share", "conduit", "media")
	got := telegramAvatarDir()
	rel, err := filepath.Rel(mediaRoot, got)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("telegramAvatarDir()=%q debe estar dentro de %q", got, mediaRoot)
	}
}

// S5/B20: la foto de usuario cacheada localmente se devuelve sin tocar la red.
func TestResolveUserAvatarURLUsesCachedFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := userAvatarFile(4242)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte("jpeg"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	p := NewTelegramPlugin()
	if got := p.resolveUserAvatarURL(context.Background(), nil, 4242, 0); got != path {
		t.Fatalf("debía devolver la foto cacheada %q, obtuvo %q", path, got)
	}
	if got := p.resolveUserAvatarURL(context.Background(), nil, 99, 0); got != "" {
		t.Fatalf("sin api y sin caché debe devolver vacío, obtuvo %q", got)
	}
}

// S5/B20: las fotos de grupos/canales se cachean por id remoto saneado.
func TestResolveChatAvatarURLUsesCachedFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	info := &peerInfo{remoteID: "c:100/200", peer: &tg.InputPeerChannel{ChannelID: 1}}
	path := chatAvatarFile(info.remoteID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte("jpeg"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	p := NewTelegramPlugin()
	if got := p.resolveChatAvatarURL(context.Background(), nil, info); got != path {
		t.Fatalf("debía devolver la foto cacheada %q, obtuvo %q", path, got)
	}
	if got := p.resolveChatAvatarURL(context.Background(), nil, &peerInfo{remoteID: "g:42", peer: &tg.InputPeerChat{ChatID: 42}}); got != "" {
		t.Fatalf("sin caché ni api debe devolver vacío, obtuvo %q", got)
	}
}
