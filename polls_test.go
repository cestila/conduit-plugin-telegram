package main

import (
	"context"
	"testing"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/cestila/ConduitOmniChat/sdk/pluginsdk"
	"github.com/gotd/td/tg"
)

// S5/B8: parseTelegramPoll conserva los bytes crudos de opción (raw_id) y los
// campos extendidos de la encuesta.
func TestParseTelegramPollKeepsRawOptionBytesAndFields(t *testing.T) {
	media := &tg.MessageMediaPoll{
		Poll: tg.Poll{
			ID:             987654,
			MultipleChoice: true,
			Quiz:           true,
			PublicVoters:   false,
			Closed:         false,
			CloseDate:      1_800_000_000,
			Creator:        true,
			Question:       tg.TextWithEntities{Text: "¿Plan?"},
			Answers: []tg.PollAnswerClass{
				&tg.PollAnswer{Text: tg.TextWithEntities{Text: "Sí"}, Option: []byte{0x01}},
				&tg.PollAnswer{Text: tg.TextWithEntities{Text: "No"}, Option: []byte{0x02}},
			},
		},
		Results: tg.PollResults{
			TotalVoters: 3,
			Results: []tg.PollAnswerVoters{
				{Option: []byte{0x01}, Voters: 2, Chosen: true},
				{Option: []byte{0x02}, Voters: 1},
			},
		},
	}
	poll := parseTelegramPoll(media)
	if poll == nil {
		t.Fatal("parseTelegramPoll devolvió nil")
	}
	if poll.PollId != "987654" || !poll.AllowMultiple || !poll.IsQuiz || poll.IsAnonymous != true || poll.CloseAtUnix != 1_800_000_000 || !poll.CreatorIsMe {
		t.Fatalf("campos extendidos mal: %+v", poll)
	}
	if len(poll.Options) != 2 || string(poll.Options[0].RawId) != "\x01" || string(poll.Options[1].RawId) != "\x02" {
		t.Fatalf("raw_id no preservado: %+v", poll.Options)
	}
	if poll.Options[0].VoteCount != 2 || !poll.Options[0].Chosen || poll.TotalVotes != 3 {
		t.Fatalf("resultados mal aplicados: %+v", poll.Options[0])
	}
}

// S5/B8: la caché PollID → Poll persiste en disco y se restaura tras reiniciar.
func TestPollCachePersistsAcrossRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p1 := NewTelegramPlugin()
	p1.accountID = "acc-1"
	poll := &conduitv1.ProtoPoll{
		PollId: "555", Question: "¿Plan?", SelectableCount: 1,
		Options: []*conduitv1.ProtoPollOption{{Id: "0", Text: "Sí", RawId: []byte{1}}},
	}
	p1.cachePoll("42", poll)

	p2 := NewTelegramPlugin()
	p2.accountID = "acc-1"
	p2.loadPollStore()
	got := p2.lookupPoll("42", "555")
	if got == nil || got.Question != "¿Plan?" || len(got.Options) != 1 || string(got.Options[0].RawId) != "\x01" {
		t.Fatalf("caché no restaurada: %+v", got)
	}
}

// S5: votar usa los bytes crudos de la opción (ans.Option), no el índice.
func TestPollOptionBytesUseRawOption(t *testing.T) {
	p := NewTelegramPlugin()
	p.cachePoll("42", &conduitv1.ProtoPoll{
		PollId: "555", Question: "q",
		Options: []*conduitv1.ProtoPollOption{
			{Id: "0", Text: "Sí", RawId: []byte{0xAA}},
			{Id: "1", Text: "No", RawId: []byte{0xBB}},
		},
	})
	got := p.pollOptionBytes("42", []string{"0", "No", "desconocida"})
	if len(got) != 3 || got[0][0] != 0xAA || got[1][0] != 0xBB || string(got[2]) != "desconocida" {
		t.Fatalf("bytes de opción inesperados: %v", got)
	}
}

// S5: el manifiesto declara poll_create.
func TestManifestDeclaresPollCreateCapability(t *testing.T) {
	p := NewTelegramPlugin()
	manifest, err := p.GetManifest(context.Background(), &conduitv1.GetManifestRequest{})
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	for _, c := range manifest.GetCapabilities() {
		if c == pluginsdk.CapabilityPollCreate {
			return
		}
	}
	t.Fatalf("falta %s: %v", pluginsdk.CapabilityPollCreate, manifest.GetCapabilities())
}

// S5: los emojis personalizados de Telegram se mapean con prefijo custom:<docID>.
func TestReactionToEmojiCustomEmoji(t *testing.T) {
	if got := reactionToEmoji(&tg.ReactionCustomEmoji{DocumentID: 12345}); got != "custom:12345" {
		t.Fatalf("emoji custom = %q, se esperaba custom:12345", got)
	}
	if got := reactionToEmoji(&tg.ReactionEmoji{Emoticon: "👍"}); got != "👍" {
		t.Fatalf("emoji estándar = %q", got)
	}
	if got := reactionToEmoji(nil); got != "" {
		t.Fatalf("nil = %q", got)
	}
}

func TestPollVotersFromVotesListResolvesUsersFromResponse(t *testing.T) {
	res := &tg.MessagesVotesList{
		Users: []tg.UserClass{
			&tg.User{ID: 101, FirstName: "Ana", LastName: "Pérez"},
			&tg.User{ID: 202, Username: "betodev"},
			&tg.User{ID: 303, Self: true, FirstName: "Carlos"},
		},
		Votes: []tg.MessagePeerVoteClass{
			&tg.MessagePeerVote{Peer: &tg.PeerUser{UserID: 101}, Date: 10},
			&tg.MessagePeerVoteMultiple{Peer: &tg.PeerUser{UserID: 202}, Date: 20},
			&tg.MessagePeerVote{Peer: &tg.PeerUser{UserID: 303}, Date: 30},
		},
	}
	voters := pollVotersFromVotesList(res, nil)
	if len(voters) != 3 {
		t.Fatalf("esperaba 3 votantes, obtuve %d: %+v", len(voters), voters)
	}
	if voters[0].GetUserId() != "u101" || voters[0].GetDisplayName() != "Ana Pérez" {
		t.Fatalf("votante 0 inesperado: %+v", voters[0])
	}
	if voters[1].GetUserId() != "u202" || voters[1].GetDisplayName() != "@betodev" {
		t.Fatalf("votante 1 inesperado: %+v", voters[1])
	}
	if voters[2].GetUserId() != "u303" || voters[2].GetDisplayName() != "Carlos" {
		t.Fatalf("votante 2 inesperado: %+v", voters[2])
	}
}
