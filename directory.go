package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/gotd/td/tg"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// directoryDefaultLimit es el tope cuando el core no pide un límite explícito.
const directoryDefaultLimit = 50

// directoryAPI es la parte de la API de Telegram que usa el directorio de
// contactos. *tg.Client la satisface; los tests inyectan un doble.
type directoryAPI interface {
	ContactsSearch(ctx context.Context, request *tg.ContactsSearchRequest) (*tg.ContactsFound, error)
}

// SearchDirectory busca contactos en el directorio del proveedor y marca los que
// ya existen en el estado local de la cuenta.
func (p *TelegramPlugin) SearchDirectory(ctx context.Context, req *conduitv1.PluginSearchDirectoryRequest) (*conduitv1.PluginSearchDirectoryResponse, error) {
	client := p.currentClient()
	if client == nil || !p.isConnected() {
		return nil, status.Error(codes.FailedPrecondition, "el plugin de Telegram no está conectado")
	}

	return p.searchDirectoryWithAPI(ctx, client.API(), req)
}

// searchDirectoryWithAPI consulta contacts.search sobre una API inyectable.
func (p *TelegramPlugin) searchDirectoryWithAPI(ctx context.Context, api directoryAPI, req *conduitv1.PluginSearchDirectoryRequest) (*conduitv1.PluginSearchDirectoryResponse, error) {
	limit := int(req.GetLimit())
	if limit <= 0 {
		limit = directoryDefaultLimit
	}

	found, err := api.ContactsSearch(ctx, &tg.ContactsSearchRequest{
		Q:     strings.TrimSpace(req.GetQuery()),
		Limit: limit,
	})
	if err != nil {
		return &conduitv1.PluginSearchDirectoryResponse{
			ErrorMessage: fmt.Sprintf("contacts.search failed: %v", err),
		}, nil
	}

	entries := p.directoryEntries(found)
	// Los usuarios encontrados quedan cacheados para poder invitarlos después
	// con sólo su remote_id. Se cachean al final para que is_known_contact
	// refleje el estado previo a esta búsqueda.
	if found != nil {
		p.cacheUsers(found.Users)
	}
	return &conduitv1.PluginSearchDirectoryResponse{Entries: entries}, nil
}

// directoryEntries traduce los usuarios encontrados al contrato del directorio.
func (p *TelegramPlugin) directoryEntries(found *tg.ContactsFound) []*conduitv1.PluginDirectoryEntry {
	if found == nil {
		return nil
	}

	entries := make([]*conduitv1.PluginDirectoryEntry, 0, len(found.Users))
	seen := make(map[string]struct{}, len(found.Users))
	for _, userClass := range found.Users {
		user, ok := userClass.(*tg.User)
		if !ok || user == nil || user.Deleted {
			continue
		}
		remoteID := userRemoteID(user.ID)
		if _, duplicate := seen[remoteID]; duplicate {
			continue
		}
		seen[remoteID] = struct{}{}

		entries = append(entries, &conduitv1.PluginDirectoryEntry{
			RemoteId:       remoteID,
			DisplayName:    userDisplayName(user),
			Phone:          userPhone(user.Phone),
			Handle:         user.Username,
			IsKnownContact: p.registeredPeer(remoteID) != nil,
		})
	}
	return entries
}

// *tg.Client implementa la interfaz usada por el directorio.
var _ directoryAPI = (*tg.Client)(nil)
