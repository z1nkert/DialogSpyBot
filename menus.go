package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func showConversationPicker(ctx context.Context, b *bot.Bot, store *MessageStore, actorUserID int64, isAdmin bool, mode string) {
	pickerMu.Lock()
	pickerStates[actorUserID] = pickerState{mode: mode}
	pickerMu.Unlock()
	renderPicker(ctx, b, store, actorUserID, isAdmin, mode, "", "week", 0)
}

func handleConversationPickerCallback(ctx context.Context, b *bot.Bot, update *models.Update, store *MessageStore, access *AccessControl) {
	handlePagedPickerCallback(ctx, b, update, store, access)
}

func showConversationActions(ctx context.Context, b *bot.Bot, store *MessageStore, actorUserID, conversationID int64, isAdmin bool) {
	var conversation ConversationSummary
	var found bool
	var err error
	if isAdmin { conversation, found, err = store.ConversationByID(ctx, conversationID) } else { conversation, found, err = store.ConversationByIDForOwner(ctx, conversationID, actorUserID) }
	if err != nil || !found { sendNotification(ctx, b, actorUserID, "Не удалось открыть карточку собеседника."); return }
	name := strings.TrimSpace(conversation.ChatTitle)
	if name == "" { name = "Собеседник" }
	username := ""
	if conversation.ChatUsername != "" { username = " · @" + strings.TrimPrefix(conversation.ChatUsername, "@") }
	last := "нет данных"
	if conversation.LastMessageAt != nil { last = conversation.LastMessageAt.Local().Format("02.01.2006 15:04") }
	text := translateBotText(actorUserID, fmt.Sprintf("<b>%s</b>%s\n💬 Сообщений: <b>%d</b> · 📎 Медиа: <b>%d</b>\n🕒 Последняя активность: <code>%s</code>\n\nВыберите раздел:", escapeHTML(name), escapeHTML(username), conversation.MessageCount, conversation.MediaCount, last))
	rows := [][]models.InlineKeyboardButton{
		{{Text:translateBotText(actorUserID, "💬 История"), CallbackData:fmt.Sprintf("dialogspy:action:history:%d",conversationID)}, {Text:translateBotText(actorUserID, "🗑 Удалённые"), CallbackData:fmt.Sprintf("dialogspy:action:deleted:%d",conversationID)}},
		{{Text:translateBotText(actorUserID, "🖼 Фото"), CallbackData:fmt.Sprintf("dialogspy:action:photo:%d",conversationID)}, {Text:translateBotText(actorUserID, "🎬 Видео"), CallbackData:fmt.Sprintf("dialogspy:action:video:%d",conversationID)}},
		{{Text:translateBotText(actorUserID, "🎙 Голосовые"), CallbackData:fmt.Sprintf("dialogspy:action:voice:%d",conversationID)}, {Text:translateBotText(actorUserID, "📄 Файлы"), CallbackData:fmt.Sprintf("dialogspy:action:file:%d",conversationID)}},
		{{Text:translateBotText(actorUserID, "🎵 Другое медиа"), CallbackData:fmt.Sprintf("dialogspy:action:other:%d",conversationID)}},
	}
	_, _ = b.SendMessage(ctx, &bot.SendMessageParams{ChatID:actorUserID, Text:text, ParseMode:models.ParseModeHTML, ReplyMarkup:&models.InlineKeyboardMarkup{InlineKeyboard:rows}})
}

func showMediaPicker(ctx context.Context, b *bot.Bot, store *MessageStore, actorUserID, conversationID int64, isAdmin bool, category string) {
	var conversation ConversationSummary
	var found bool
	var items []StoredMessage
	var err error
	if isAdmin {
		conversation, found, err = store.ConversationByID(ctx, conversationID)
		if err == nil && found {
			items, err = store.MediaByConversation(ctx, conversationID, 50)
		}
	} else {
		conversation, found, err = store.ConversationByIDForOwner(ctx, conversationID, actorUserID)
		if err == nil && found {
			items, err = store.MediaByConversationForOwner(ctx, conversationID, actorUserID, 50)
		}
	}
	if err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Не удалось загрузить медиа: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
		return
	}
	if !found {
		sendNotification(ctx, b, actorUserID, "Диалог не найден.")
		return
	}
	filtered := make([]StoredMessage, 0, len(items))
	for _, item := range items {
		matches := false
		switch category {
		case "photo": matches = item.MediaType == "photo"
		case "video": matches = item.MediaType == "video" || item.MediaType == "animation" || item.MediaType == "video_note"
		case "voice": matches = item.MediaType == "voice"
		case "file": matches = item.MediaType == "file"
		case "other": matches = item.MediaType == "audio" || item.MediaType == "sticker"
		}
		if matches { filtered = append(filtered, item) }
	}
	items = filtered
	if len(items) == 0 {
		sendNotification(ctx, b, actorUserID, "В этой категории пока нет сохранённых медиа.")
		return
	}

	rows := make([][]models.InlineKeyboardButton, 0, len(items))
	for _, item := range items {
		label := fmt.Sprintf("%s · %s", item.MessageDate.Local().Format("02.01 15:04"), mediaTypeLabel(item.MediaType))
		if len([]rune(label)) > 48 {
			label = string([]rune(label)[:45]) + "…"
		}
		rows = append(rows, []models.InlineKeyboardButton{{
			Text: label,
			CallbackData: fmt.Sprintf("dialogspy:mediaitem:%d:%d", conversationID, item.MessageID),
		}})
	}
	_, _ = b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: actorUserID,
		Text: translateBotText(actorUserID, fmt.Sprintf("Медиа · %s\nДиалог: «%s»\nВыберите файл:", categoryLabel(category), escapeHTML(conversation.ChatTitle))),
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	})
}

func categoryLabel(category string) string {
	switch category { case "photo": return "Фото"; case "video": return "Видео и кружки"; case "voice": return "Голосовые"; case "file": return "Файлы"; default: return "Другое медиа" }
}

func sendSelectedMedia(ctx context.Context, b *bot.Bot, store *MessageStore, actorUserID, conversationID int64, messageID int, isAdmin bool) {
	var conversation ConversationSummary
	var found bool
	var items []StoredMessage
	var err error
	if isAdmin {
		conversation, found, err = store.ConversationByID(ctx, conversationID)
		if err == nil && found {
			items, err = store.MediaByConversation(ctx, conversationID, 50)
		}
	} else {
		conversation, found, err = store.ConversationByIDForOwner(ctx, conversationID, actorUserID)
		if err == nil && found {
			items, err = store.MediaByConversationForOwner(ctx, conversationID, actorUserID, 50)
		}
	}
	if err != nil || !found {
		sendNotification(ctx, b, actorUserID, "Не удалось открыть выбранное медиа.")
		return
	}
	for _, item := range items {
		if item.MessageID != messageID {
			continue
		}
		prefix := fmt.Sprintf("<b>%s</b> · <code>%s</code> · %s",
			escapeHTML(conversation.ChatTitle),
			item.MessageDate.Local().Format("02.01.2006 15:04"),
			escapeHTML(storedSender(item)),
		)
		if err := sendStoredMedia(ctx, b, actorUserID, item, prefix); err != nil {
			sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Не удалось отправить медиа: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
		}
		return
	}
	sendNotification(ctx, b, actorUserID, "Этот файл больше недоступен в архиве.")
}
