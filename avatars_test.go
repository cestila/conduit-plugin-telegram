package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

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
