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
	pickerMu.Lock()
	pickerStates[actorUserID] = pickerState{mode: mode}
	pickerMu.Unlock()
	renderPicker(ctx, b, store, actorUserID, isAdmin, mode, "", 0)
}

func handleConversationPickerCallback(ctx context.Context, b *bot.Bot, update *models.Update, store *MessageStore, access *AccessControl) {
	handlePagedPickerCallback(ctx, b, update, store, access)
}

func showMediaPicker(ctx context.Context, b *bot.Bot, store *MessageStore, actorUserID, conversationID int64, isAdmin bool) {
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
	if len(items) == 0 {
		sendNotification(ctx, b, actorUserID, "В этом диалоге нет доступных обычных архивных медиа.")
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
		Text: fmt.Sprintf("Медиа из диалога «%s». Выберите файл:", escapeHTML(conversation.ChatTitle)),
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	})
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
