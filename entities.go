package main

import (
	"strings"
	"unicode/utf16"

	conduitv1 "github.com/cestila/ConduitOmniChat/sdk/conduitv1"
	"github.com/gotd/td/tg"
)

// utf16Len cuenta unidades UTF-16 como exige Telegram para offset/length.
func utf16Len(text string) int {
	return len(utf16.Encode([]rune(text)))
}

// telegramEntitiesToProto traduce las entidades de un mensaje de Telegram al
// contrato ProtoTextEntity (offsets en UTF-16, tal como llegan).
func telegramEntitiesToProto(entities []tg.MessageEntityClass, text string) []*conduitv1.ProtoTextEntity {
	if len(entities) == 0 {
		return nil
	}
	units := utf16.Encode([]rune(text))
	textSlice := func(offset, length int) string {
		if offset < 0 || length <= 0 || offset+length > len(units) {
			return ""
		}
		return string(utf16.Decode(units[offset : offset+length]))
	}
	out := make([]*conduitv1.ProtoTextEntity, 0, len(entities))
	for _, ec := range entities {
		if ec == nil {
			continue
		}
		entity := &conduitv1.ProtoTextEntity{}
		switch e := ec.(type) {
		case *tg.MessageEntityBold:
			entity.Kind, entity.Offset, entity.Length = "bold", int32(e.Offset), int32(e.Length)
		case *tg.MessageEntityItalic:
			entity.Kind, entity.Offset, entity.Length = "italic", int32(e.Offset), int32(e.Length)
		case *tg.MessageEntityUnderline:
			entity.Kind, entity.Offset, entity.Length = "underline", int32(e.Offset), int32(e.Length)
		case *tg.MessageEntityStrike:
			entity.Kind, entity.Offset, entity.Length = "strike", int32(e.Offset), int32(e.Length)
		case *tg.MessageEntityCode:
			entity.Kind, entity.Offset, entity.Length = "code", int32(e.Offset), int32(e.Length)
		case *tg.MessageEntityPre:
			entity.Kind, entity.Offset, entity.Length, entity.Language = "pre", int32(e.Offset), int32(e.Length), e.Language
		case *tg.MessageEntityBlockquote:
			entity.Kind, entity.Offset, entity.Length = "blockquote", int32(e.Offset), int32(e.Length)
		case *tg.MessageEntitySpoiler:
			entity.Kind, entity.Offset, entity.Length = "spoiler", int32(e.Offset), int32(e.Length)
		case *tg.MessageEntityTextURL:
			entity.Kind, entity.Offset, entity.Length, entity.Url = "text_link", int32(e.Offset), int32(e.Length), e.URL
		case *tg.MessageEntityURL:
			entity.Kind, entity.Offset, entity.Length = "url", int32(e.Offset), int32(e.Length)
			entity.Url = textSlice(e.Offset, e.Length)
		case *tg.MessageEntityMention:
			entity.Kind, entity.Offset, entity.Length, entity.Mention = "mention", int32(e.Offset), int32(e.Length), textSlice(e.Offset, e.Length)
		case *tg.MessageEntityMentionName:
			entity.Kind, entity.Offset, entity.Length = "text_mention", int32(e.Offset), int32(e.Length)
			entity.UserId = userRemoteID(e.UserID)
		case *tg.MessageEntityHashtag:
			entity.Kind, entity.Offset, entity.Length = "hashtag", int32(e.Offset), int32(e.Length)
		case *tg.MessageEntityEmail:
			entity.Kind, entity.Offset, entity.Length = "url", int32(e.Offset), int32(e.Length)
			entity.Url = "mailto:" + textSlice(e.Offset, e.Length)
		default:
			continue
		}
		out = append(out, entity)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// parseMarkdownEntities convierte el Markdown que produce la barra del
// compositor (**bold**, __underline__, ~~strike~~, `code`, ```pre```, *italic*,
// _italic_, ||spoiler||) en entidades nativas de Telegram, devolviendo el texto
// limpio sin marcadores. Los enlaces y menciones se dejan como texto plano para
// que Telegram los detecte con sus propias entidades automáticas.
func parseMarkdownEntities(text string) (string, []tg.MessageEntityClass) {
	var plain strings.Builder
	var entities []tg.MessageEntityClass
	var walk func(input string, depth int)
	walk = func(input string, depth int) {
		i := 0
		for i < len(input) {
			var marker, kind string
			for _, candidate := range []struct{ token, name string }{
				{"```", "pre"}, {"**", "bold"}, {"__", "underline"}, {"~~", "strike"},
				{"||", "spoiler"}, {"`", "code"}, {"*", "italic"}, {"_", "italic"},
			} {
				if strings.HasPrefix(input[i:], candidate.token) {
					marker, kind = candidate.token, candidate.name
					break
				}
			}
			if marker == "" || depth > 4 {
				// Carácter UTF-16 a la vez para mantener offsets exactos.
				r, size := decodeRune(input[i:])
				plain.WriteRune(r)
				i += size
				continue
			}
			end := strings.Index(input[i+len(marker):], marker)
			if end < 0 || end == 0 {
				r, size := decodeRune(input[i:])
				plain.WriteRune(r)
				i += size
				continue
			}
			inner := input[i+len(marker) : i+len(marker)+end]
			content := inner
			language := ""
			if kind == "pre" {
				if nl := strings.IndexByte(inner, '\n'); nl > 0 {
					first := strings.TrimSpace(inner[:nl])
					if first != "" && !strings.ContainsAny(first, " \t") {
						language = first
						content = inner[nl+1:]
					}
				}
				content = strings.TrimPrefix(content, "\n")
				content = strings.TrimSuffix(content, "\n")
			}
			startUnit := utf16Len(plain.String())
			walk(content, depth+1)
			lengthUnit := utf16Len(plain.String()) - startUnit
			offset := startUnit
			length := lengthUnit
			switch kind {
			case "bold":
				entities = append(entities, &tg.MessageEntityBold{Offset: offset, Length: length})
			case "italic":
				entities = append(entities, &tg.MessageEntityItalic{Offset: offset, Length: length})
			case "underline":
				entities = append(entities, &tg.MessageEntityUnderline{Offset: offset, Length: length})
			case "strike":
				entities = append(entities, &tg.MessageEntityStrike{Offset: offset, Length: length})
			case "code":
				entities = append(entities, &tg.MessageEntityCode{Offset: offset, Length: length})
			case "pre":
				entities = append(entities, &tg.MessageEntityPre{Offset: offset, Length: length, Language: language})
			case "spoiler":
				entities = append(entities, &tg.MessageEntitySpoiler{Offset: offset, Length: length})
			}
			i += len(marker) + end + len(marker)
		}
	}
	walk(text, 0)
	result := plain.String()
	// Orden estable por offset (Telegram lo exige para entidades anidadas).
	for i := 0; i < len(entities); i++ {
		for j := i + 1; j < len(entities); j++ {
			oi, oj := entityOffset(entities[i]), entityOffset(entities[j])
			if oj < oi {
				entities[i], entities[j] = entities[j], entities[i]
			}
		}
	}
	return result, entities
}

func decodeRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 1
}

func entityOffset(e tg.MessageEntityClass) int {
	switch v := e.(type) {
	case *tg.MessageEntityBold:
		return v.Offset
	case *tg.MessageEntityItalic:
		return v.Offset
	case *tg.MessageEntityUnderline:
		return v.Offset
	case *tg.MessageEntityStrike:
		return v.Offset
	case *tg.MessageEntityCode:
		return v.Offset
	case *tg.MessageEntityPre:
		return v.Offset
	case *tg.MessageEntitySpoiler:
		return v.Offset
	}
	return 0
}

// entitiesToProtoForTest expone la conversión con texto para tests.
func entitiesToProtoForTest(entities []tg.MessageEntityClass, text string) []*conduitv1.ProtoTextEntity {
	return telegramEntitiesToProto(entities, text)
}

func intsToInt32(values []int) []int32 {
	if len(values) == 0 {
		return nil
	}
	out := make([]int32, len(values))
	for i, v := range values {
		out[i] = int32(v)
	}
	return out
}
