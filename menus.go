package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func showConversationPicker(ctx context.Context, b *bot.Bot, store *MessageStore, actorUserID int64, isAdmin bool, mode string) {
	var conversations []ConversationSummary
	var err error
	if isAdmin {
		conversations, err = store.ListConversations(ctx, 50)
	} else {
		conversations, err = store.ListConversationsForOwner(ctx, actorUserID, 50)
	}
	if err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Не удалось загрузить список собеседников: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
		return
	}
	if len(conversations) == 0 {
		sendNotification(ctx, b, actorUserID, "Пока нет сохранённых диалогов.")
		return
	}

	rows := make([][]models.InlineKeyboardButton, 0, len(conversations))
	for _, conv := range conversations {
		label := strings.TrimSpace(conv.ChatTitle)
		if conv.ChatUsername != "" {
			label = "@" + strings.TrimPrefix(conv.ChatUsername, "@")
		}
		if label == "" {
			label = "Собеседник"
		}
		if len([]rune(label)) > 48 {
			label = string([]rune(label)[:45]) + "…"
		}
		rows = append(rows, []models.InlineKeyboardButton{{
			Text: label,
			CallbackData: fmt.Sprintf("dialogspy:%s:%d", mode, conv.ID),
		}})
	}

	title := "Выберите собеседника, чтобы открыть историю:"
	if mode == "media" {
		title = "Выберите собеседника, чтобы открыть его медиа:"
	}
	markup := &models.InlineKeyboardMarkup{InlineKeyboard: rows}
	if _, err := b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: actorUserID,
		Text: title,
		ReplyMarkup: markup,
	}); err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Не удалось показать список: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
	}
}

func handleConversationPickerCallback(ctx context.Context, b *bot.Bot, update *models.Update, store *MessageStore, access *AccessControl) {
	if update == nil || update.CallbackQuery == nil {
		return
	}
	q := update.CallbackQuery
	_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID})
	actorUserID := q.From.ID
	if !access.IsAllowed(actorUserID) {
		sendNotification(ctx, b, actorUserID, guestRestrictedText())
		return
	}

	parts := strings.Split(q.Data, ":")
	if len(parts) != 3 || parts[0] != "dialogspy" {
		return
	}
	conversationID, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || conversationID <= 0 {
		sendNotification(ctx, b, actorUserID, "Не удалось определить выбранный диалог.")
		return
	}
	isAdmin := access.IsAdmin(actorUserID)
	switch parts[1] {
	case "history":
		handleHistoryCommand(ctx, b, store, actorUserID, []string{strconv.FormatInt(conversationID, 10), "30"}, isAdmin)
	case "media":
		handleMediaCommand(ctx, b, store, actorUserID, []string{strconv.FormatInt(conversationID, 10), "10"}, isAdmin)
	}
}
