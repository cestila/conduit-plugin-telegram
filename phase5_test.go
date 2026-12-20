package main

import (
	"context"
	"testing"
	"time"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
)

func TestInviteHashAndSplitDisplayName(t *testing.T) {
	cases := map[string]string{
		"https://t.me/joinchat/AbC123": "AbC123",
		"https://t.me/+XyZ987?start=1": "XyZ987",
		"+ABC":                         "ABC",
	}
	for in, want := range cases {
		if got := inviteHash(in); got != want {
			t.Errorf("inviteHash(%q) = %q; want %q", in, got, want)
		}
	}
	first, last := splitDisplayName("Ana María Pérez")
	if first != "Ana" || last != "María Pérez" {
		t.Errorf("splitDisplayName inesperado: %q %q", first, last)
	}
	f1, l1 := splitDisplayName("Solo")
	if f1 != "Solo" || l1 != "" {
		t.Errorf("splitDisplayName de una palabra: %q %q", f1, l1)
	}
}

func TestSubmitAuthStepInteractiveFlow(t *testing.T) {
	p := NewTelegramPlugin()
	p.pendingAuthCh = make(chan string, 1)
	if err := p.setPendingAuthStep("phone_code", "PHONE_CODE", "Ingresá el código"); err != nil {
		t.Fatalf("setPendingAuthStep: %v", err)
	}
	select {
	case ev := <-p.eventCh:
		if ev.GetEventType() != "auth.step_required" || ev.GetAuthStepId() != "phone_code" || ev.GetAuthStepKind() != "PHONE_CODE" {
			t.Fatalf("evento auth inesperado: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("no se emitió auth.step_required")
	}
	if _, err := p.SubmitAuthStep(context.Background(), &conduitv1.PluginSubmitAuthStepRequest{StepId: "password", Value: "x"}); err != nil {
		t.Fatalf("paso incorrecto: %v", err)
	} else if resp, _ := p.SubmitAuthStep(context.Background(), &conduitv1.PluginSubmitAuthStepRequest{StepId: "password", Value: "x"}); resp.GetSuccess() {
		t.Fatal("un paso distinto al pendiente no debía aceptarse")
	}
	resp, err := p.SubmitAuthStep(context.Background(), &conduitv1.PluginSubmitAuthStepRequest{StepId: "phone_code", Value: "12345"})
	if err != nil || !resp.GetSuccess() {
		t.Fatalf("SubmitAuthStep válido: %v %+v", err, resp)
	}
	value, err := p.waitAuthStep(context.Background(), "phone_code")
	if err != nil || value != "12345" {
		t.Fatalf("waitAuthStep debía recibir el código: %q %v", value, err)
	}
	p.clearPendingAuthStep()
	resp2, err := p.SubmitAuthStep(context.Background(), &conduitv1.PluginSubmitAuthStepRequest{StepId: "phone_code", Value: "999"})
	if err != nil || resp2.GetSuccess() {
		t.Fatalf("sin paso pendiente debía rechazar: %v %+v", err, resp2)
	}
}
