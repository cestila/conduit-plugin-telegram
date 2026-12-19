package main

import (
	"encoding/json"
	"testing"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/tg"
)

func TestBuildDialogFilterFromFolder(t *testing.T) {
	lookup := func(remoteID string) *peerInfo {
		switch remoteID {
		case userRemoteID(1001):
			return &peerInfo{remoteID: remoteID, peer: &tg.InputPeerUser{UserID: 1001, AccessHash: 7}}
		case channelRemoteID(2002):
			return &peerInfo{remoteID: remoteID, peer: &tg.InputPeerChannel{ChannelID: 2002, AccessHash: 9}}
		}
		return nil
	}
	folder := &conduitv1.Folder{
		Title:      "Trabajo",
		RemoteId:   "3",
		FilterJson: `{"contacts":true,"exclude_muted":true,"include":["` + userRemoteID(1001) + `","desconocido"],"exclude":["` + channelRemoteID(2002) + `"]}`,
	}
	df, err := buildDialogFilter(folder, lookup)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if df.ID != 3 || df.Title.Text != "Trabajo" {
		t.Fatalf("id/título inesperados: %d %q", df.ID, df.Title.Text)
	}
	if !df.Contacts || !df.ExcludeMuted || df.Groups || df.Bots {
		t.Fatalf("flags inesperados: %+v", df)
	}
	if len(df.IncludePeers) != 1 {
		t.Fatalf("include debía resolver 1 peer conocido, resolvió %d", len(df.IncludePeers))
	}
	if _, ok := df.IncludePeers[0].(*tg.InputPeerUser); !ok {
		t.Fatalf("include debía ser InputPeerUser, fue %T", df.IncludePeers[0])
	}
	if len(df.ExcludePeers) != 1 {
		t.Fatalf("exclude debía resolver 1 peer conocido, resolvió %d", len(df.ExcludePeers))
	}
	// filter_json inválido y título vacío son errores de validación.
	if _, err := buildDialogFilter(&conduitv1.Folder{Title: "X", FilterJson: "{malo"}, lookup); err == nil {
		t.Fatalf("filter_json inválido debía fallar")
	}
	if _, err := buildDialogFilter(&conduitv1.Folder{Title: "  "}, lookup); err == nil {
		t.Fatalf("título vacío debía fallar")
	}
}

func TestFolderFromDialogFilterRoundTrip(t *testing.T) {
	df := &tg.DialogFilter{
		ID:    5,
		Title: tg.TextWithEntities{Text: "Clientes"},
		IncludePeers: []tg.InputPeerClass{
			&tg.InputPeerUser{UserID: 1001},
			&tg.InputPeerChannel{ChannelID: 2002},
		},
		ExcludePeers: []tg.InputPeerClass{&tg.InputPeerChat{ChatID: 3003}},
	}
	df.SetGroups(true)

	folder := folderFromDialogFilter(nil, df, 2, "acc-tg")
	if folder == nil {
		t.Fatalf("folder nil")
	}
	if folder.Provider != "telegram" || folder.AccountId != "acc-tg" || folder.RemoteId != "5" || folder.Title != "Clientes" || folder.Position != 2 {
		t.Fatalf("metadatos inesperados: %+v", folder)
	}
	var parsed folderFilterJSON
	if err := json.Unmarshal([]byte(folder.FilterJson), &parsed); err != nil {
		t.Fatalf("filter_json inválido: %v", err)
	}
	if !parsed.Groups || parsed.Contacts {
		t.Fatalf("flags inesperados: %+v", parsed)
	}
	if len(parsed.Include) != 2 || len(parsed.Exclude) != 1 {
		t.Fatalf("listas inesperadas: %+v", parsed)
	}
	// El JSON generado se puede volver a convertir a DialogFilter.
	back, err := buildDialogFilter(folder, func(string) *peerInfo {
		return &peerInfo{peer: &tg.InputPeerUser{UserID: 1}}
	})
	if err != nil {
		t.Fatalf("round-trip: %v", err)
	}
	if back.ID != 5 || back.Title.Text != "Clientes" || !back.Groups {
		t.Fatalf("round-trip perdió datos: %+v", back)
	}
}
