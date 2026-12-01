package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gotd/td/tg"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeDirectoryAPI registra la consulta y devuelve el resultado configurado.
type fakeDirectoryAPI struct {
	req   *tg.ContactsSearchRequest
	found *tg.ContactsFound
	err   error
}

func (f *fakeDirectoryAPI) ContactsSearch(_ context.Context, req *tg.ContactsSearchRequest) (*tg.ContactsFound, error) {
	f.req = req
	return f.found, f.err
}

func TestSearchDirectoryHonoursQueryAndLimit(t *testing.T) {
	p := NewTelegramPlugin()
	// Un contacto ya sincronizado: debe salir marcado como conocido.
	p.rememberPeer(&peerInfo{
		remoteID: "u1",
		kind:     kindUser,
		id:       1,
		title:    "Ana",
		peer:     &tg.InputPeerUser{UserID: 1, AccessHash: 10},
	})
	api := &fakeDirectoryAPI{found: &tg.ContactsFound{Users: []tg.UserClass{
		&tg.User{ID: 1, FirstName: "Ana", LastName: "Dueña", Username: "ana", Phone: "5491100000001"},
		&tg.User{ID: 2, FirstName: "Beto", Username: "beto", Phone: "5491100000002"},
	}}}

	resp, err := p.searchDirectoryWithAPI(context.Background(), api, &conduitv1.PluginSearchDirectoryRequest{
		AccountId: "tg-acc-1",
		Query:     "  ana  ",
		Limit:     25,
	})
	if err != nil {
		t.Fatalf("SearchDirectory devolvió error: %v", err)
	}
	if api.req == nil {
		t.Fatal("no se llamó a contacts.search")
	}
	if api.req.Q != "ana" {
		t.Fatalf("query no respetada: %q", api.req.Q)
	}
	if api.req.Limit != 25 {
		t.Fatalf("limit no respetado: %d", api.req.Limit)
	}
	if len(resp.GetEntries()) != 2 {
		t.Fatalf("se esperaban 2 entradas, obtenidas %d: %+v", len(resp.GetEntries()), resp.GetEntries())
	}

	known := resp.GetEntries()[0]
	if known.GetRemoteId() != "u1" || known.GetDisplayName() != "Ana Dueña" || known.GetPhone() != "+5491100000001" || known.GetHandle() != "ana" {
		t.Fatalf("entrada conocida mal mapeada: %+v", known)
	}
	if !known.GetIsKnownContact() {
		t.Fatalf("u1 debía marcarse como contacto conocido: %+v", known)
	}

	unknown := resp.GetEntries()[1]
	if unknown.GetRemoteId() != "u2" || unknown.GetDisplayName() != "Beto" {
		t.Fatalf("entrada desconocida mal mapeada: %+v", unknown)
	}
	if unknown.GetIsKnownContact() {
		t.Fatalf("u2 no debía marcarse como contacto conocido: %+v", unknown)
	}

	// La búsqueda cachea los usuarios para que después se puedan invitar.
	if p.lookupPeer("u2") == nil {
		t.Fatal("el usuario encontrado debía quedar cacheado para poder invitarlo")
	}
}

func TestSearchDirectoryUsesDefaultLimit(t *testing.T) {
	for _, limit := range []int32{0, -7} {
		p := NewTelegramPlugin()
		api := &fakeDirectoryAPI{found: &tg.ContactsFound{}}
		_, err := p.searchDirectoryWithAPI(context.Background(), api, &conduitv1.PluginSearchDirectoryRequest{
			Query: "ada",
			Limit: limit,
		})
		if err != nil {
			t.Fatalf("SearchDirectory devolvió error: %v", err)
		}
		if api.req == nil || api.req.Limit != directoryDefaultLimit {
			t.Fatalf("limit %d debía usar el tope por defecto %d: %+v", limit, directoryDefaultLimit, api.req)
		}
	}
}

func TestSearchDirectoryProviderErrorKeepsSelectorAlive(t *testing.T) {
	p := NewTelegramPlugin()
	api := &fakeDirectoryAPI{err: errors.New("SEARCH_QUERY_EMPTY")}

	resp, err := p.searchDirectoryWithAPI(context.Background(), api, &conduitv1.PluginSearchDirectoryRequest{
		Query: "x",
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("un rechazo del proveedor no debía ser error gRPC: %v", err)
	}
	if len(resp.GetEntries()) != 0 {
		t.Fatalf("sin resultados no debía haber entradas: %+v", resp.GetEntries())
	}
	if !strings.Contains(resp.GetErrorMessage(), "SEARCH_QUERY_EMPTY") {
		t.Fatalf("el motivo no se muestra: %q", resp.GetErrorMessage())
	}
}

func TestSearchDirectoryGuards(t *testing.T) {
	_, err := NewTelegramPlugin().SearchDirectory(context.Background(), &conduitv1.PluginSearchDirectoryRequest{Query: "x"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("se esperaba FailedPrecondition, obtenido %v", err)
	}
}
