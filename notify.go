package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const (
	maxMediaBackupBytes = 50 << 20
	maxCaptionLen       = 1000
	maxMessageLen       = 3800
)

func sendNotification(ctx context.Context, b *bot.Bot, userID int64, text string) {
	text = translateBotText(userID, text)
	_, err := b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID:    userID,
		Text:      text,
		ParseMode: models.ParseModeHTML,
		ReplyMarkup: &models.ReplyKeyboardMarkup{
			Keyboard: [][]models.KeyboardButton{
				{{Text: translateBotText(userID, "🌐 Веб-панель")}},
				{{Text: translateBotText(userID, "ℹ️ Что умеет бот?")}},
			},
			ResizeKeyboard: true,
			IsPersistent:   true,
			InputFieldPlaceholder: translateBotText(userID, "Выберите раздел DialogSpy…"),
		},
	})
	if err != nil {
		log.Printf("failed to send message to chat %d: %v", userID, err)
	}
}

func sendLongNotification(ctx context.Context, b *bot.Bot, userID int64, text string) {
	if len(text) <= maxMessageLen {
		sendNotification(ctx, b, userID, text)
		return
	}

	parts := strings.Split(text, "\n")
	var chunk strings.Builder
	for _, line := range parts {
		next := line + "\n"
		if chunk.Len()+len(next) > maxMessageLen && chunk.Len() > 0 {
			sendNotification(ctx, b, userID, chunk.String())
			chunk.Reset()
		}
		chunk.WriteString(next)
	}

	if chunk.Len() > 0 {
		sendNotification(ctx, b, userID, chunk.String())
	}
}

func sendMediaBackup(
	ctx context.Context,
	b *bot.Bot,
	userID int64,
	mediaType string,
	mediaFileID string,
	caption string,
) error {
	err := sendMediaByFileID(ctx, b, userID, mediaType, mediaFileID, caption)
	if err == nil {
		return nil
	}

	if !shouldRetryMediaAsUpload(err) {
		return err
	}

	return sendMediaByUpload(ctx, b, userID, mediaType, mediaFileID, caption)
}

func sendStoredMedia(ctx context.Context, b *bot.Bot, userID int64, msg StoredMessage, prefix string) error {
	if msg.MediaType == "" { return fmt.Errorf("message has no media") }

	mediaType := msg.MediaType
	mediaBytes := msg.MediaBytes
	mediaFilename := msg.MediaFilename
	// Older archive rows may have stored OGG voice notes as generic documents.
	// Inspect the OGG payload so Opus voice notes are re-sent with sendVoice,
	// while ordinary OGG audio remains an audio attachment.
	if mediaType == "file" && isOggAudioFile(mediaFilename, msg.MediaMIME) {
		if len(mediaBytes) == 0 && msg.MediaFileID != "" {
			if downloaded, err := downloadTelegramFileWithRetry(ctx, b, msg.MediaFileID, maxMediaBackupBytes, 4, 250*time.Millisecond); err == nil {
				mediaBytes = downloaded.Data
				if downloaded.Filename != "" { mediaFilename = downloaded.Filename }
			}
		}
		if len(mediaBytes) > 0 {
			if bytes.Contains(mediaBytes, []byte("OpusHead")) { mediaType = "voice" } else { mediaType = "audio" }
		}
	}

	caption := strings.TrimSpace(prefix)
	if msg.Caption != "" {
		if caption != "" { caption += "\n\n" }
		caption += msg.Caption
	}
	caption = trimCaption(caption)
	if mediaType == "sticker" || mediaType == "video_note" {
		if caption != "" {
			if _, err := b.SendMessage(ctx, &bot.SendMessageParams{ChatID: userID, Text: caption, ParseMode: models.ParseModeHTML}); err != nil { return err }
		}
		caption = ""
	}
	if len(mediaBytes) > 0 {
		filename := strings.TrimSpace(mediaFilename)
		if filename == "" { filename = defaultMediaFilename(mediaType) }
		return sendMediaUpload(ctx, b, userID, mediaType, &models.InputFileUpload{Filename: filename, Data: bytes.NewReader(mediaBytes)}, caption)
	}
	if msg.MediaFileID != "" { return sendMediaByFileID(ctx, b, userID, mediaType, msg.MediaFileID, caption) }
	return fmt.Errorf("no media bytes or media file id")
}

func isOggAudioFile(filename, mimeType string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	return ext == ".oga" || ext == ".ogg" || ext == ".opus" || mimeType == "audio/ogg" || mimeType == "audio/opus"
}

func defaultMediaFilename(mediaType string) string {
	switch mediaType {
	case "photo": return "photo.jpg"
	case "video", "animation", "video_note": return mediaType + ".mp4"
	case "voice": return "voice.ogg"
	case "audio": return "audio.mp3"
	case "sticker": return "sticker.webp"
	default: return "file.bin"
	}
}

func sendMediaByFileID(ctx context.Context, b *bot.Bot, userID int64, mediaType, mediaFileID, caption string) error {
	caption = trimCaption(caption)
	file := &models.InputFileString{Data: mediaFileID}
	switch mediaType {
	case "photo":
		_, err := b.SendPhoto(ctx, &bot.SendPhotoParams{ChatID: userID, Photo: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	case "video":
		_, err := b.SendVideo(ctx, &bot.SendVideoParams{ChatID: userID, Video: file, Caption: caption, ParseMode: models.ParseModeHTML, SupportsStreaming: true}); return err
	case "animation":
		_, err := b.SendAnimation(ctx, &bot.SendAnimationParams{ChatID: userID, Animation: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	case "video_note":
		_, err := b.SendVideoNote(ctx, &bot.SendVideoNoteParams{ChatID: userID, VideoNote: file}); return err
	case "voice":
		_, err := b.SendVoice(ctx, &bot.SendVoiceParams{ChatID: userID, Voice: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	case "audio":
		_, err := b.SendAudio(ctx, &bot.SendAudioParams{ChatID: userID, Audio: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	case "sticker":
		_, err := b.SendSticker(ctx, &bot.SendStickerParams{ChatID: userID, Sticker: file}); return err
	case "file":
		_, err := b.SendDocument(ctx, &bot.SendDocumentParams{ChatID: userID, Document: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	default: return fmt.Errorf("unsupported media type: %s", mediaType)
	}
}

func sendMediaUpload(ctx context.Context, b *bot.Bot, userID int64, mediaType string, upload *models.InputFileUpload, caption string) error {
	caption = trimCaption(caption)
	file := models.InputFile(upload)
	switch mediaType {
	case "photo":
		_, err := b.SendPhoto(ctx, &bot.SendPhotoParams{ChatID: userID, Photo: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	case "video":
		_, err := b.SendVideo(ctx, &bot.SendVideoParams{ChatID: userID, Video: file, Caption: caption, ParseMode: models.ParseModeHTML, SupportsStreaming: true}); return err
	case "animation":
		_, err := b.SendAnimation(ctx, &bot.SendAnimationParams{ChatID: userID, Animation: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	case "video_note":
		_, err := b.SendVideoNote(ctx, &bot.SendVideoNoteParams{ChatID: userID, VideoNote: file}); return err
	case "voice":
		upload.Filename = "voice.ogg"
		_, err := b.SendVoice(ctx, &bot.SendVoiceParams{ChatID: userID, Voice: upload, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	case "audio":
		_, err := b.SendAudio(ctx, &bot.SendAudioParams{ChatID: userID, Audio: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	case "sticker":
		_, err := b.SendSticker(ctx, &bot.SendStickerParams{ChatID: userID, Sticker: file}); return err
	case "file":
		_, err := b.SendDocument(ctx, &bot.SendDocumentParams{ChatID: userID, Document: file, Caption: caption, ParseMode: models.ParseModeHTML}); return err
	default: return fmt.Errorf("unsupported media type: %s", mediaType)
	}
}

func sendMediaByUpload(ctx context.Context, b *bot.Bot, userID int64, mediaType, mediaFileID, caption string) error {
	downloaded, err := downloadTelegramFileWithRetry(ctx, b, mediaFileID, maxMediaBackupBytes, 4, 250*time.Millisecond)
	if err != nil { return err }
	filename := downloaded.Filename
	if filename == "" { filename = defaultMediaFilename(mediaType) }
	return sendMediaUpload(ctx, b, userID, mediaType, &models.InputFileUpload{Filename: filename, Data: bytes.NewReader(downloaded.Data)}, caption)
}

func shouldRetryMediaAsUpload(err error) bool {
	lowerErr := strings.ToLower(err.Error())
	return strings.Contains(lowerErr, "can't use file of type")
}

func trimCaption(caption string) string {
	if len(caption) <= maxCaptionLen {
		return caption
	}
	return caption[:maxCaptionLen-1] + "…"
}
