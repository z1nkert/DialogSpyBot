package main

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func handleUpdate(
	ctx context.Context,
	b *bot.Bot,
	update *models.Update,
	store *MessageStore,
	access *AccessControl,
	mediaMaxBytes int64,
	webPublicURL string,
	webToken string,
) {
	if update.Message != nil && update.Message.Text != "" {
		if update.Message.From != nil {
			if handlePickerSearchText(ctx, b, update.Message, store, access) {
				return
			}
			handleCommandMessage(ctx, b, update.Message, store, access, webPublicURL, webToken)
		}
		return
	}

	if update.BusinessConnection != nil {
		bc := update.BusinessConnection
		if !access.IsAllowed(bc.User.ID) {
			return
		}
		connectedAt := time.Now().UTC()
		if bc.Date > 0 {
			connectedAt = time.Unix(bc.Date, 0).UTC()
		}

		if err := store.UpsertBusinessAccount(
			ctx,
			bc.ID,
			bc.User.ID,
			bc.User.Username,
			fullName(&bc.User),
			bc.UserChatID,
			bc.IsEnabled,
			connectedAt,
		); err != nil {
			log.Printf("failed to upsert business account %s: %v", bc.ID, err)
		}

		if err := store.UpsertSubscriber(
			ctx,
			bc.User.ID,
			bc.User.Username,
			fullName(&bc.User),
			access.IsAdmin(bc.User.ID),
			bc.UserChatID,
		); err != nil {
			log.Printf("failed to upsert business subscriber %d: %v", bc.User.ID, err)
		}
		return
	}

	if update.BusinessMessage != nil {
		if !isAllowedBusinessConnection(ctx, store, access, update.BusinessMessage.BusinessConnectionID) {
			return
		}
		msg := update.BusinessMessage

		if err := saveMessageSnapshot(ctx, b, store, msg, "created", mediaMaxBytes); err != nil {
			log.Printf("failed to save business message: %v", err)
		} else if !isBusinessOwnerUser(ctx, store, msg.BusinessConnectionID, msg.Chat.ID, msg.From) {
			mediaType, _, _, _ := extractMediaMetaFromMessage(msg)
			if mediaType == "photo" || mediaType == "video" {
				stored, found, getErr := store.Get(ctx, msg.BusinessConnectionID, msg.Chat.ID, msg.ID)
				if getErr != nil {
					log.Printf("failed to load saved incoming media: %v", getErr)
				} else if found {
					eventID, eventFound, eventErr := store.LatestEventID(ctx, msg.BusinessConnectionID, msg.Chat.ID, msg.ID, "created")
					if eventErr != nil {
						log.Printf("failed to find incoming media event: %v", eventErr)
					} else if eventFound && (len(stored.MediaBytes) > 0 || stored.MediaFileID != "") {
						notice := "📷 Сохранено новое фото\n<b>Чат:</b> " + escapeHTML(stored.ChatTitle)
						if mediaType == "video" {
							notice = "🎬 Сохранено новое видео\n<b>Чат:</b> " + escapeHTML(stored.ChatTitle)
						}
						notifySavedEvent(ctx, b, recipientIDsByConnection(ctx, store, msg.BusinessConnectionID), notice, stored.ConversationID, eventID, true)
					}
				}
			}
		}

		if isBusinessOwnerUser(ctx, store, msg.BusinessConnectionID, msg.Chat.ID, msg.From) {
			maybeBackupMediaOnReply(ctx, b, msg, store, access, mediaMaxBytes)
		}
		return
	}

	if update.EditedBusinessMessage != nil {
		if !isAllowedBusinessConnection(ctx, store, access, update.EditedBusinessMessage.BusinessConnectionID) {
			return
		}
		edited := update.EditedBusinessMessage

		// Read the previous snapshot before SaveMessage replaces it with the edited version.
		previous, previousExists, err := store.Get(ctx, edited.BusinessConnectionID, edited.Chat.ID, edited.ID)
		if err != nil {
			log.Printf("failed to load previous message version: %v", err)
		}
		if err := saveMessageSnapshot(ctx, b, store, edited, "edited", mediaMaxBytes); err != nil {
			log.Printf("failed to save edited message: %v", err)
		}

		actor := "Администратор"
		if edited.From != nil {
			actor = escapeHTML(fullName(edited.From))
			if edited.From.Username != "" {
				actor += " (@" + escapeHTML(strings.TrimPrefix(edited.From.Username, "@")) + ")"
			}
		}
		notification := fmt.Sprintf(
			"%s изменил(а) сообщение ✏️\n\n@DialogKeeper",
			actor,
		)
		stored, storedExists, storedErr := store.Get(ctx, edited.BusinessConnectionID, edited.Chat.ID, edited.ID)
		if storedErr != nil { log.Printf("failed to load saved edited message: %v", storedErr) }
		eventID, eventExists, eventErr := store.LatestEventID(ctx, edited.BusinessConnectionID, edited.Chat.ID, edited.ID, "edited")
		if eventErr != nil { log.Printf("failed to find edited event: %v", eventErr) }
		hasSavedContent := previousExists && storedExists && eventExists &&
			(strings.TrimSpace(previous.Text) != "" || strings.TrimSpace(previous.Caption) != "" || previous.MediaType != "") &&
			(strings.TrimSpace(stored.Text) != "" || strings.TrimSpace(stored.Caption) != "" || stored.MediaType != "")
		notifySavedEvent(ctx, b, recipientIDsByConnection(ctx, store, edited.BusinessConnectionID), notification, stored.ConversationID, eventID, hasSavedContent)
		return
	}

	if update.DeletedBusinessMessages != nil {
		if !isAllowedBusinessConnection(ctx, store, access, update.DeletedBusinessMessages.BusinessConnectionID) {
			return
		}
		deleted := update.DeletedBusinessMessages
		bizConnID := deleted.BusinessConnectionID
		chatID := deleted.Chat.ID
		now := time.Now().UTC()
		recipientIDs := recipientIDsByConnection(ctx, store, bizConnID)

		for _, messageID := range deleted.MessageIDs {
			original, exists, err := store.MarkDeleted(ctx, bizConnID, chatID, messageID, now)
			if err != nil {
				log.Printf("failed to mark message as deleted: %v", err)
				continue
			}
			if !exists {
				continue
			}
			eventID, eventExists, eventErr := store.LatestEventID(ctx, bizConnID, chatID, messageID, "deleted")
			if eventErr != nil { log.Printf("failed to find deleted event: %v", eventErr) }
			if !eventExists { eventID = 0 }
			queueDeletedMessageNotification(b, recipientIDs, getChatTitle(deleted.Chat), original, eventID)
		}
	}
}

func saveMessageSnapshot(
	ctx context.Context,
	b *bot.Bot,
	store *MessageStore,
	msg *models.Message,
	eventType string,
	mediaMaxBytes int64,
) error {
	mediaType, mediaFileID, mediaFilename, mediaMIME := extractMediaMetaFromMessage(msg)
	var mediaBytes []byte

	if mediaType != "" && mediaFileID != "" {
		downloaded, err := downloadTelegramFileWithRetry(ctx, b, mediaFileID, mediaMaxBytes, 4, 250*time.Millisecond)
		if err != nil {
			log.Printf("media download skipped (message_id=%d): %v", msg.ID, err)
		} else {
			mediaFilename = downloaded.Filename
			mediaMIME = downloaded.MIME
			mediaBytes = downloaded.Data
		}
	}

	eventTime := time.Now().UTC()
	if eventType == "edited" && msg.EditDate > 0 {
		eventTime = time.Unix(int64(msg.EditDate), 0).UTC()
	} else if msg.Date > 0 {
		eventTime = time.Unix(int64(msg.Date), 0).UTC()
	}

	replyToMessageID := 0
	if msg.ReplyToMessage != nil {
		replyToMessageID = msg.ReplyToMessage.ID
	}
	isOwner := isBusinessOwnerUser(ctx, store, msg.BusinessConnectionID, msg.Chat.ID, msg.From)

	snapshot := MessageSnapshot{
		BusinessConnectionID: msg.BusinessConnectionID,
		ChatID:               msg.Chat.ID,
		ChatTitle:            getChatTitle(msg.Chat),
		ChatUsername:         msg.Chat.Username,
		MessageID:            msg.ID,
		FromUserID:           userID(msg.From),
		FromUsername:         username(msg.From),
		FromName:             fullName(msg.From),
		IsOwner:              isOwner,
		Text:                 msg.Text,
		Caption:              msg.Caption,
		MediaType:            mediaType,
		MediaFileID:          mediaFileID,
		MediaFilename:        mediaFilename,
		MediaMIME:            mediaMIME,
		MediaBytes:           mediaBytes,
		ReplyToMessageID:     replyToMessageID,
		EventTime:            eventTime,
	}

	return store.SaveMessage(ctx, snapshot, eventType)
}

func maybeBackupMediaOnReply(
	ctx context.Context,
	b *bot.Bot,
	msg *models.Message,
	store *MessageStore,
	access *AccessControl,
	mediaMaxBytes int64,
) {
	if msg.ReplyToMessage == nil {
		return
	}

	repliedID := msg.ReplyToMessage.ID
	if repliedID == 0 {
		return
	}

	stored, exists, err := store.Get(ctx, msg.BusinessConnectionID, msg.Chat.ID, repliedID)
	if err != nil {
		log.Printf("failed to load replied message from db: %v", err)
		return
	}
	if exists && stored.BackedUp {
		return
	}

	mediaType := stored.MediaType
	mediaFileID := stored.MediaFileID
	mediaCaption := stored.Caption

	if mediaFileID == "" {
		mediaType, mediaFileID = extractMediaFromMessage(msg.ReplyToMessage)
		mediaCaption = msg.ReplyToMessage.Caption
	}
	if mediaFileID == "" || mediaType == "" {
		return
	}
	if mediaType != "photo" && mediaType != "video" {
		return 
	}
	backupMessage := stored
	backupMessage.MediaType = mediaType
	backupMessage.MediaFileID = mediaFileID
	if backupMessage.Caption == "" {
		backupMessage.Caption = mediaCaption
	}

	if len(backupMessage.MediaBytes) == 0 && backupMessage.MediaFileID != "" {
		downloaded, err := downloadTelegramFileWithRetry(ctx, b, backupMessage.MediaFileID, mediaMaxBytes, 4, 250*time.Millisecond)
		if err != nil {
			log.Printf("reply media download skipped (message_id=%d): %v", repliedID, err)
		} else {
			backupMessage.MediaBytes = downloaded.Data
			backupMessage.MediaFilename = downloaded.Filename
			backupMessage.MediaMIME = downloaded.MIME

			if _, err := store.UpdateMediaPayload(
				ctx,
				msg.BusinessConnectionID,
				msg.Chat.ID,
				repliedID,
				downloaded.Filename,
				downloaded.MIME,
				downloaded.Data,
			); err != nil {
				log.Printf("failed to persist reply media bytes: %v", err)
			}
		}
	}

	if !exists {
		replyToMessageID := 0
		if msg.ReplyToMessage != nil && msg.ReplyToMessage.ReplyToMessage != nil {
			replyToMessageID = msg.ReplyToMessage.ReplyToMessage.ID
		}

		eventTime := time.Now().UTC()
		if msg.ReplyToMessage != nil && msg.ReplyToMessage.Date > 0 {
			eventTime = time.Unix(int64(msg.ReplyToMessage.Date), 0).UTC()
		}

		snapshot := MessageSnapshot{
			BusinessConnectionID: msg.BusinessConnectionID,
			ChatID:               msg.Chat.ID,
			ChatTitle:            getChatTitle(msg.Chat),
			ChatUsername:         msg.Chat.Username,
			MessageID:            repliedID,
			FromUserID:           userID(msg.ReplyToMessage.From),
			FromUsername:         username(msg.ReplyToMessage.From),
			FromName:             fullName(msg.ReplyToMessage.From),
			IsOwner:              isBusinessOwnerUser(ctx, store, msg.BusinessConnectionID, msg.Chat.ID, msg.ReplyToMessage.From),
			Text:                 msg.ReplyToMessage.Text,
			Caption:              backupMessage.Caption,
			MediaType:            backupMessage.MediaType,
			MediaFileID:          backupMessage.MediaFileID,
			MediaFilename:        backupMessage.MediaFilename,
			MediaMIME:            backupMessage.MediaMIME,
			MediaBytes:           backupMessage.MediaBytes,
			ReplyToMessageID:     replyToMessageID,
			EventTime:            eventTime,
		}

		if err := store.SaveMessage(ctx, snapshot, "reply_backup"); err != nil {
			log.Printf("failed to create replied message snapshot for backup: %v", err)
		} else {
			exists = true
		}
	}

	prefix := fmt.Sprintf(
		"💾 <b>Сохранено по reply</b>\n<b>Чат:</b> %s\n<b>Тип:</b> %s",
		escapeHTML(getChatTitle(msg.Chat)),
		mediaTypeLabel(mediaType),
	)

	recipientIDs := recipientIDsByConnection(ctx, store, msg.BusinessConnectionID)
	if len(recipientIDs) == 0 && msg.From != nil && msg.From.ID > 0 {
		recipientIDs = append(recipientIDs, msg.From.ID)
	}
	delivered := false
	var lastErr error
	for _, userID := range recipientIDs {
		if err := sendStoredMedia(ctx, b, userID, backupMessage, prefix); err != nil {
			lastErr = err
			continue
		}
		delivered = true
	}
	if !delivered {
		errText := "unknown error"
		if lastErr != nil {
			errText = lastErr.Error()
		}
		notifyRecipientsByConnection(
			ctx,
			b,
			store,
			msg.BusinessConnectionID,
			fmt.Sprintf("%s Не удалось сохранить медиа: <code>%s</code>", botStyle.Warn, escapeHTML(errText)),
		)
		return
	}

	if exists {
		if _, err := store.MarkBackedUp(ctx, msg.BusinessConnectionID, msg.Chat.ID, repliedID); err != nil {
			log.Printf("failed to mark message as backed up: %v", err)
		}
	}

	notifyRecipientsByConnection(
		ctx,
		b,
		store,
		msg.BusinessConnectionID,
		fmt.Sprintf(
			"%s Сохранено по reply: %s (%s)",
			botStyle.Check,
			mediaTypeLabel(mediaType),
			escapeHTML(getChatTitle(msg.Chat)),
		),
	)
}

func notifyUserIDs(ctx context.Context, b *bot.Bot, userIDs []int64, text string) {
	for _, userID := range userIDs {
		sendNotification(ctx, b, userID, text)
	}
}

func recipientIDsByConnection(ctx context.Context, store *MessageStore, businessConnectionID string) []int64 {
	ids, err := store.RecipientChatIDsByBusinessConnection(ctx, businessConnectionID)
	if err != nil {
		log.Printf("failed to resolve recipients for business connection %s: %v", businessConnectionID, err)
		return nil
	}
	return ids
}

func notifyRecipientsByConnection(
	ctx context.Context,
	b *bot.Bot,
	store *MessageStore,
	businessConnectionID string,
	text string,
) {
	notifyUserIDs(ctx, b, recipientIDsByConnection(ctx, store, businessConnectionID), text)
}

func isBusinessOwnerUser(
	ctx context.Context,
	store *MessageStore,
	businessConnectionID string,
	chatID int64,
	from *models.User,
) bool {
	if from == nil || strings.TrimSpace(businessConnectionID) == "" {
		return false
	}

	ownerID, found, err := store.BusinessOwnerID(ctx, businessConnectionID)
	if err != nil {
		log.Printf("failed to resolve business owner for %s: %v", businessConnectionID, err)
		return false
	}
	if !found {
		// Fallback for old connections without BusinessConnection update yet:
		// in business private chats customer messages usually have from.id == chat.id.
		if chatID != 0 && from.ID != 0 {
			return from.ID != chatID
		}
		return false
	}

	return from.ID == ownerID
}

func extractMediaFromMessage(msg *models.Message) (string, string) {
	mediaType, mediaFileID, _, _ := extractMediaMetaFromMessage(msg)
	return mediaType, mediaFileID
}

func extractMediaMetaFromMessage(msg *models.Message) (string, string, string, string) {
	if msg == nil { return "", "", "", "" }
	if len(msg.Photo) > 0 { return "photo", msg.Photo[len(msg.Photo)-1].FileID, "photo.jpg", "image/jpeg" }
	if msg.Video != nil { return "video", msg.Video.FileID, msg.Video.FileName, msg.Video.MimeType }
	if msg.Animation != nil {
		filename := strings.TrimSpace(msg.Animation.FileName)
		if filename == "" { filename = "animation.mp4" }
		mimeType := strings.TrimSpace(msg.Animation.MimeType)
		if mimeType == "" { mimeType = "video/mp4" }
		return "animation", msg.Animation.FileID, filename, mimeType
	}
	if msg.VideoNote != nil { return "video_note", msg.VideoNote.FileID, "video_note.mp4", "video/mp4" }
	if msg.Voice != nil {
		mimeType := strings.TrimSpace(msg.Voice.MimeType)
		if mimeType == "" { mimeType = "audio/ogg" }
		return "voice", msg.Voice.FileID, "voice.ogg", mimeType
	}
	if msg.Audio != nil {
		filename := strings.TrimSpace(msg.Audio.FileName)
		if filename == "" {
			filename = "audio"
			if strings.Contains(strings.ToLower(msg.Audio.MimeType), "mpeg") { filename = "audio.mp3"
			} else if strings.Contains(strings.ToLower(msg.Audio.MimeType), "ogg") { filename = "audio.ogg" }
		}
		return "audio", msg.Audio.FileID, filename, msg.Audio.MimeType
	}
	if msg.Sticker != nil {
		filename, mimeType := "sticker.webp", "image/webp"
		if msg.Sticker.IsVideo { filename, mimeType = "sticker.webm", "video/webm"
		} else if msg.Sticker.IsAnimated { filename, mimeType = "sticker.tgs", "application/x-tgsticker" }
		return "sticker", msg.Sticker.FileID, filename, mimeType
	}
	if msg.Document != nil {
		filename := strings.TrimSpace(msg.Document.FileName)
		if filename == "" { filename = "file.bin" }
		mimeType := strings.TrimSpace(msg.Document.MimeType)
		if mimeType == "" { mimeType = "application/octet-stream" }
		return "file", msg.Document.FileID, filename, mimeType
	}
	return "", "", "", ""
}

func detectMediaType(mimeType string, fileName string) string {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(mimeType, "image/"): return "photo"
	case strings.HasPrefix(mimeType, "video/"): return "video"
	case strings.HasPrefix(mimeType, "audio/"): return "audio"
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".heic": return "photo"
	case ".mp4", ".mov", ".m4v", ".webm": return "video"
	case ".mp3", ".m4a", ".aac", ".flac", ".wav", ".oga", ".ogg": return "audio"
	default: return ""
	}
}

func messageMainContent(text, caption string) string {
	if text != "" {
		return text
	}
	return caption
}

func mediaTypeLabel(mediaType string) string {
	switch mediaType {
	case "photo": return "фото"
	case "video": return "видео"
	case "animation": return "анимация / GIF"
	case "video_note": return "видеосообщение-кружок"
	case "voice": return "голосовое сообщение"
	case "audio": return "аудиофайл"
	case "sticker": return "стикер"
	case "file": return "документ / файл"
	default: return "медиа"
	}
}

func userID(user *models.User) int64 {
	if user == nil {
		return 0
	}
	return user.ID
}

func username(user *models.User) string {
	if user == nil {
		return ""
	}
	return user.Username
}

func fullName(user *models.User) string {
	if user == nil {
		return ""
	}
	name := strings.TrimSpace(user.FirstName + " " + user.LastName)
	if name != "" {
		return name
	}
	if user.Username != "" {
		return "@" + user.Username
	}
	return fmt.Sprintf("User %d", user.ID)
}

func isAllowedBusinessConnection(ctx context.Context, store *MessageStore, access *AccessControl, connectionID string) bool {
	ownerID, found, err := store.BusinessOwnerID(ctx, connectionID)
	if err != nil {
		log.Printf("failed to check business connection owner: %v", err)
		return false
	}
	return found && access.IsAllowed(ownerID)
}
