package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
)

const (
	systemSender = "telegram-system"
)

// errPasswordNeeded indica que la cuenta exige contraseña de nube (2FA).
var errPasswordNeeded = errors.New("la cuenta de Telegram tiene contraseña de nube (2FA)")

// parseAPIID valida y convierte el api_id de Telegram.
func parseAPIID(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, errors.New("faltan credenciales de Telegram: api_id")
	}
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("api_id de Telegram inválido: %q", raw)
	}
	return id, nil
}

// sessionPath devuelve la ruta del archivo de sesión MTProto de la cuenta.
func (p *TelegramPlugin) sessionPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	dir := filepath.Join(home, ".local", "share", "conduit", "telegram")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("⚠️ no se pudo crear el directorio de sesión de Telegram %s: %v", dir, err)
	}
	name := sanitizeAccountName(p.accountID)
	return filepath.Join(dir, "session-"+name+".json")
}

// hasSavedSession informa si existe un archivo de sesión con contenido.
func hasSavedSession(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > 0
}

// sanitizeAccountName convierte un identificador de cuenta en un nombre de archivo seguro.
func sanitizeAccountName(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

// run mantiene vivo el cliente MTProto hasta que se cancele el contexto.
// Si la sesión se cae por un error transitorio, reintenta con backoff; los
// errores permanentes de autenticación (sesión revocada, cuenta desactivada,
// 2FA faltante) se informan y no se reintentan.
func (p *TelegramPlugin) run(ctx context.Context) {
	defer func() {
		p.mu.Lock()
		p.running = false
		p.connected = false
		p.pairing = false
		p.client = nil
		p.mu.Unlock()
	}()

	const (
		initialBackoff = 5 * time.Second
		maxBackoff     = time.Minute
	)
	backoff := initialBackoff

	for {
		if ctx.Err() != nil {
			return
		}

		dispatcher := tg.NewUpdateDispatcher()
		loggedIn := qrlogin.OnLoginToken(dispatcher)
		dispatcher.OnNewMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateNewMessage) error {
			p.handleMessage(&e, u.Message)
			return nil
		})
		dispatcher.OnNewChannelMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateNewChannelMessage) error {
			p.handleMessage(&e, u.Message)
			return nil
		})
		dispatcher.OnMessageReactions(func(ctx context.Context, e tg.Entities, u *tg.UpdateMessageReactions) error {
			p.handleReactionUpdate(u)
			return nil
		})
		dispatcher.OnMessagePoll(func(ctx context.Context, e tg.Entities, u *tg.UpdateMessagePoll) error {
			p.handlePollUpdate(u)
			return nil
		})
		dispatcher.OnEditMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateEditMessage) error {
			p.handleEditMessage(&e, u.Message)
			return nil
		})
		dispatcher.OnEditChannelMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateEditChannelMessage) error {
			p.handleEditMessage(&e, u.Message)
			return nil
		})
		dispatcher.OnDeleteMessages(func(ctx context.Context, e tg.Entities, u *tg.UpdateDeleteMessages) error {
			p.handleDeleteMessages(u.Messages)
			return nil
		})
		dispatcher.OnDeleteChannelMessages(func(ctx context.Context, e tg.Entities, u *tg.UpdateDeleteChannelMessages) error {
			p.handleDeleteChannelMessages(u.ChannelID, u.Messages)
			return nil
		})
		dispatcher.OnReadHistoryInbox(func(ctx context.Context, e tg.Entities, u *tg.UpdateReadHistoryInbox) error {
			p.handleReadHistoryInbox(u)
			return nil
		})
		dispatcher.OnReadChannelInbox(func(ctx context.Context, e tg.Entities, u *tg.UpdateReadChannelInbox) error {
			p.handleReadChannelInbox(u)
			return nil
		})
		// Los temas de un foro cambian sin mensajes: estos updates disparan un resync del foro.
		dispatcher.OnChannel(func(ctx context.Context, e tg.Entities, u *tg.UpdateChannel) error {
			p.handleChannelUpdate(u.ChannelID)
			return nil
		})
		// Recibos salientes: el contacto leyó nuestros mensajes.
		dispatcher.OnReadHistoryOutbox(func(ctx context.Context, e tg.Entities, u *tg.UpdateReadHistoryOutbox) error {
			p.handleReadOutbox(u.Peer, u.MaxID)
			return nil
		})
		dispatcher.OnReadChannelOutbox(func(ctx context.Context, e tg.Entities, u *tg.UpdateReadChannelOutbox) error {
			p.handleReadOutbox(&tg.PeerChannel{ChannelID: u.ChannelID}, u.MaxID)
			return nil
		})
		// Pins en vivo.
		dispatcher.OnPinnedMessages(func(ctx context.Context, e tg.Entities, u *tg.UpdatePinnedMessages) error {
			p.handlePinnedMessages(u.Peer, u.Messages, u.Pinned)
			return nil
		})
		dispatcher.OnPinnedChannelMessages(func(ctx context.Context, e tg.Entities, u *tg.UpdatePinnedChannelMessages) error {
			p.handlePinnedMessages(&tg.PeerChannel{ChannelID: u.ChannelID}, u.Messages, u.Pinned)
			return nil
		})
		// Typing entrante y presencia.
		dispatcher.OnUserTyping(func(ctx context.Context, e tg.Entities, u *tg.UpdateUserTyping) error {
			p.handleTyping(userRemoteID(u.UserID), u.Action)
			return nil
		})
		dispatcher.OnChatUserTyping(func(ctx context.Context, e tg.Entities, u *tg.UpdateChatUserTyping) error {
			p.handleTyping(groupRemoteID(u.ChatID), u.Action)
			return nil
		})
		dispatcher.OnChannelUserTyping(func(ctx context.Context, e tg.Entities, u *tg.UpdateChannelUserTyping) error {
			p.handleTyping(channelRemoteID(u.ChannelID), u.Action)
			return nil
		})
		dispatcher.OnUserStatus(func(ctx context.Context, e tg.Entities, u *tg.UpdateUserStatus) error {
			p.handleUserStatus(u.UserID, u.Status)
			return nil
		})

		// updates.Manager ordena los updates y recupera los huecos (UpdatesTooLong)
		// con updates.getDifference / getChannelDifference.
		updateManager := updates.New(updates.Config{
			Handler: topicUpdateHandler{UpdateDispatcher: dispatcher, plugin: p},
		})

		client := telegram.NewClient(p.apiID, p.apiHash, telegram.Options{
			SessionStorage: &session.FileStorage{Path: p.sessionPath()},
			UpdateHandler:  updateManager,
			Device: telegram.DeviceConfig{
				DeviceModel:    "ConduitOmniChat",
				SystemVersion:  "Linux",
				AppVersion:     "0.1.0",
				SystemLangCode: "en",
				LangCode:       "en",
			},
		})

		p.mu.Lock()
		p.client = client
		p.mu.Unlock()

		err := client.Run(ctx, func(ctx context.Context) error {
			return p.authenticate(ctx, client, loggedIn, updateManager)
		})
		if ctx.Err() != nil {
			return
		}

		if err != nil {
			log.Printf("❌ sesión de Telegram terminada: %v", err)
			p.emitAuthError(err)
			p.eventCh <- &conduitv1.PluginEvent{
				EventType:      "channel.disconnected",
				RemoteSenderId: "telegram-system",
				Body:           err.Error(),
				SentAtUnix:     time.Now().Unix(),
			}
			if isPermanentSessionError(err) {
				return
			}
			log.Printf("🔄 reconectando Telegram en %s", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < maxBackoff {
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
			continue
		}
		return
	}
}

// isPermanentSessionError indica si reintentar la sesión no tiene sentido: hace
// falta que el usuario re-autentique o corrija credenciales.
func isPermanentSessionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errPasswordNeeded) {
		return true
	}
	for _, code := range []string{
		"AUTH_KEY_UNREGISTERED", "AUTH_KEY_INVALID", "AUTH_KEY_DUPLICATED",
		"SESSION_REVOKED", "SESSION_EXPIRED", "USER_DEACTIVATED", "USER_DEACTIVATED_BAN",
		"USER_BANNED_IN_CHANNEL",
	} {
		if tgerr.Is(err, code) {
			return true
		}
	}
	return false
}

// topicUpdateHandler intercepta los updates de temas fijados antes de delegar en el
// dispatcher normal. gotd v0.162.0 no genera los tipos UpdateChannelPinnedTopic(s),
// así que se reconocen por el nombre del tipo generado y se leen por reflexión.
type topicUpdateHandler struct {
	tg.UpdateDispatcher
	plugin *TelegramPlugin
}

// Handle revisa los updates internos y dispara el resync del foro afectado.
func (h topicUpdateHandler) Handle(ctx context.Context, u tg.UpdatesClass) error {
	if h.plugin != nil {
		for _, inner := range innerUpdates(u) {
			switch typeName(inner) {
			case "UpdateChannelPinnedTopic", "UpdateChannelPinnedTopics":
				if peer, ok := pinnedTopicPeer(inner); ok {
					h.plugin.handlePinnedForumTopics(peer)
				}
			}
		}
	}
	return h.UpdateDispatcher.Handle(ctx, u)
}

// innerUpdates aplana un contenedor de updates en sus updates internos.
func innerUpdates(u tg.UpdatesClass) []tg.UpdateClass {
	switch v := u.(type) {
	case *tg.UpdateShort:
		if v != nil && v.Update != nil {
			return []tg.UpdateClass{v.Update}
		}
	case *tg.Updates:
		if v != nil {
			return v.Updates
		}
	case *tg.UpdatesCombined:
		if v != nil {
			return v.Updates
		}
	}
	return nil
}

// typeName devuelve el nombre del tipo sin paquete ni puntero ("*tg.Foo" -> "Foo").
func typeName(v any) string {
	name := fmt.Sprintf("%T", v)
	name = strings.TrimPrefix(name, "*")
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		name = name[idx+1:]
	}
	return name
}

// pinnedTopicPeer extrae el peer de un update de temas fijados. Existe solo porque
// gotd v0.162.0 no expone esos tipos: se leen por reflexión sin romper la compilación.
func pinnedTopicPeer(u tg.UpdateClass) (tg.PeerClass, bool) {
	value := reflect.ValueOf(u)
	if !value.IsValid() || value.Kind() != reflect.Ptr || value.IsNil() {
		return nil, false
	}
	field := value.Elem().FieldByName("Peer")
	if !field.IsValid() || !field.CanInterface() {
		return nil, false
	}
	peer, ok := field.Interface().(tg.PeerClass)
	return peer, ok
}

// authenticate espera a que la cuenta esté autorizada y luego sincroniza.
func (p *TelegramPlugin) authenticate(ctx context.Context, client *telegram.Client, loggedIn qrlogin.LoggedIn, updateManager *updates.Manager) error {
	authStatus, err := client.Auth().Status(ctx)
	if err != nil {
		return fmt.Errorf("consultando el estado de la sesión: %w", err)
	}

	if !authStatus.Authorized {
		p.mu.RLock()
		phone := p.phone
		p.mu.RUnlock()
		if phone != "" {
			if err := p.authenticatePhone(ctx, client, phone); err != nil {
				return fmt.Errorf("login por teléfono: %w", err)
			}
		} else if _, err := client.QR().Auth(ctx, loggedIn, p.showQR); err != nil {
			if tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
				if err := p.submitCloudPassword(ctx, client); err != nil {
					return err
				}
			} else {
				return fmt.Errorf("login por QR: %w", err)
			}
		}
	}

	p.mu.Lock()
	p.connected = true
	p.pairing = false
	p.mu.Unlock()

	// Restaurar la caché persistente PollID → Poll antes de procesar updates.
	p.loadPollStore()

	p.emit(&conduitv1.PluginEvent{
		EventType:       "channel.ready",
		RemoteMessageId: "connected",
		RemoteSenderId:  systemSender,
		Body:            "Sesión de Telegram conectada",
		SentAtUnix:      time.Now().Unix(),
	})

	// El manager de updates arranca tras el login: recupera huecos (UpdatesTooLong)
	// y entrega los updates ordenados al dispatcher.
	if updateManager != nil {
		if self, selfErr := client.Self(ctx); selfErr == nil && self != nil {
			go func() {
				if runErr := updateManager.Run(ctx, client.API(), self.ID, updates.AuthOptions{}); runErr != nil && ctx.Err() == nil {
					log.Printf("⚠️ gestor de updates de Telegram terminó: %v", runErr)
				}
			}()
		} else if selfErr != nil {
			log.Printf("⚠️ no se pudo leer el usuario propio para el gestor de updates: %v", selfErr)
		}
	}

	p.syncDialogs(ctx, client)
	// Resync continuo de temas: updates de foro (con debounce) y barrido periódico.
	p.startTopicSync(ctx, client.API())

	<-ctx.Done()
	return nil
}

// submitCloudPassword completa el login cuando la cuenta exige 2FA.
func (p *TelegramPlugin) submitCloudPassword(ctx context.Context, client *telegram.Client) error {
	p.mu.RLock()
	password := p.password
	p.mu.RUnlock()

	if password == "" {
		return errPasswordNeeded
	}
	if _, err := client.Auth().Password(ctx, password); err != nil {
		return fmt.Errorf("contraseña de nube (2FA) rechazada: %w", err)
	}
	return nil
}

// showQR publica el enlace de login para que la GUI lo dibuje como QR.
// qrlogin.Auth vuelve a llamar a esta función con cada token renovado.
func (p *TelegramPlugin) showQR(ctx context.Context, token qrlogin.Token) error {
	url := token.URL()
	log.Printf("📷 Escanea con Telegram (Ajustes → Dispositivos → Vincular desktop): %s", url)
	p.emit(&conduitv1.PluginEvent{
		EventType:       "channel.auth_qr",
		RemoteMessageId: "qr-code",
		RemoteSenderId:  systemSender,
		Body:            url,
		SentAtUnix:      time.Now().Unix(),
	})
	return nil
}

// emitAuthError publica un fallo de autenticación para que la GUI explique qué falta.
func (p *TelegramPlugin) emitAuthError(err error) {
	message := err.Error()
	if errors.Is(err, errPasswordNeeded) {
		message = "La cuenta de Telegram pide contraseña de nube (2FA). Agrégala en las credenciales de la cuenta y vuelve a conectar."
	}
	p.emit(&conduitv1.PluginEvent{
		EventType:       "channel.auth_error",
		RemoteMessageId: "auth-error",
		RemoteSenderId:  systemSender,
		Body:            message,
		SentAtUnix:      time.Now().Unix(),
	})
}

// emit encola un evento hacia el core sin bloquear el hilo de red.
func (p *TelegramPlugin) emit(event *conduitv1.PluginEvent) {
	select {
	case p.eventCh <- event:
	default:
		log.Printf("⚠️ buffer de eventos de Telegram lleno, se descarta %s", event.GetEventType())
	}
}

// currentClient devuelve el cliente activo, si lo hay.
func (p *TelegramPlugin) currentClient() *telegram.Client {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.client
}

// handleReadHistoryInbox procesa lecturas en chats DM o grupos básicos.
func (p *TelegramPlugin) handleReadHistoryInbox(u *tg.UpdateReadHistoryInbox) {
	if u == nil || u.Peer == nil {
		return
	}
	remoteID, kind, _ := remoteIDForPeer(u.Peer)
	if remoteID == "" {
		return
	}
	phoneHint := ""
	if kind == kindUser {
		if info := p.lookupPeer(remoteID); info != nil {
			phoneHint = info.phone
		}
	}
	event := &conduitv1.PluginEvent{
		EventType:       "messages.read",
		RemoteSenderId:  remoteID,
		ChatJid:         remoteID,
		RemoteMessageId: strconv.Itoa(u.MaxID),
		SentAtUnix:      time.Now().Unix(),
		IdentityPhone:   phoneHint,
	}
	if kind != kindUser {
		p.applyServerIdentity(event, remoteID, 0)
	}
	p.emit(event)
}

// handleReadChannelInbox procesa lecturas en canales o supergrupos.
func (p *TelegramPlugin) handleReadChannelInbox(u *tg.UpdateReadChannelInbox) {
	if u == nil {
		return
	}
	remoteID := channelRemoteID(u.ChannelID)
	event := &conduitv1.PluginEvent{
		EventType:       "messages.read",
		RemoteSenderId:  remoteID,
		ChatJid:         remoteID,
		RemoteMessageId: strconv.Itoa(u.MaxID),
		SentAtUnix:      time.Now().Unix(),
	}
	p.applyServerIdentity(event, remoteID, 0)
	p.emit(event)
}
