package main

import (
	"context"
	"testing"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/tg"
)

func TestTelegramCallSummaryAndRsvp(t *testing.T) {
	if got := telegramCallSummary("missed", 0, false); got != "Llamada perdida" {
		t.Fatalf("resumen de llamada perdida: %q", got)
	}
	if got := telegramCallSummary("ended", 42, true); got != "Videollamada · 42 s" {
		t.Fatalf("resumen de videollamada: %q", got)
	}
	if got := telegramCallSummary("ended", 0, false); got != "Llamada" {
		t.Fatalf("resumen vacío: %q", got)
	}
	if got := storyMediaContentType(&tg.MessageMediaPhoto{}); got != "image" {
		t.Fatalf("foto debía ser image: %q", got)
	}
	if got := storyMediaContentType(&tg.MessageMediaDocument{}); got != "video" {
		t.Fatalf("documento debía ser video: %q", got)
	}
	if got := storyMediaContentType(nil); got != "text" {
		t.Fatalf("sin media debía ser text: %q", got)
	}
	p := NewTelegramPlugin()
	resp, err := p.SendEventRsvp(context.Background(), &conduitv1.PluginEventRsvpRequest{Response: "going"})
	if err != nil || resp.GetSuccess() || resp.GetErrorMessage() == "" {
		t.Fatalf("RSVP TG debía informar que no está soportado: %v %+v", err, resp)
	}
}
