package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot"
)

const deletedNotificationWindow = 5 * time.Second

type deletedNotificationKey struct {
	businessConnectionID string
	chatID               int64
	senderID             int64
	senderName           string
}

type deletedNotificationBatch struct {
	bot         *bot.Bot
	recipients  []int64
	chatTitle   string
	items       []string
	timer       *time.Timer
}

var deletedNotificationBatches = struct {
	sync.Mutex
	items map[deletedNotificationKey]*deletedNotificationBatch
}{items: make(map[deletedNotificationKey]*deletedNotificationBatch)}

func queueDeletedMessageNotification(b *bot.Bot, recipients []int64, chatTitle string, msg StoredMessage) {
	if b == nil || len(recipients) == 0 {
		return
	}

	sender := strings.TrimSpace(storedSender(msg))
	if sender == "" {
		sender = "Неизвестный отправитель"
	}
	key := deletedNotificationKey{
		businessConnectionID: msg.BusinessConnectionID,
		chatID:               msg.ChatID,
		senderID:             msg.FromUserID,
		senderName:           sender,
	}

	content := strings.TrimSpace(msg.Text)
	if content == "" {
		content = strings.TrimSpace(msg.Caption)
	}
	if msg.MediaType != "" {
		label := "Медиа"
		switch msg.MediaType {
		case "photo":
			label = "Фото"
		case "video":
			label = "Видео"
		case "file":
			label = "Файл"
		}
		if content != "" {
			content = "🖼 " + label + ": " + content
		} else {
			content = "🖼 " + label
		}
	}
	if content == "" {
		content = "Сообщение без текста"
	}
	item := fmt.Sprintf("• %s", escapeHTML(content))

	deletedNotificationBatches.Lock()
	batch := deletedNotificationBatches.items[key]
	if batch == nil {
		batch = &deletedNotificationBatch{
			bot:        b,
			recipients: append([]int64(nil), recipients...),
			chatTitle:  chatTitle,
		}
		deletedNotificationBatches.items[key] = batch
	}
	batch.items = append(batch.items, item)
	if batch.timer != nil {
		batch.timer.Stop()
	}
	batch.timer = time.AfterFunc(deletedNotificationWindow, func() {
		flushDeletedNotificationBatch(key)
	})
	deletedNotificationBatches.Unlock()
}

func flushDeletedNotificationBatch(key deletedNotificationKey) {
	deletedNotificationBatches.Lock()
	batch := deletedNotificationBatches.items[key]
	if batch == nil {
		deletedNotificationBatches.Unlock()
		return
	}
	delete(deletedNotificationBatches.items, key)
	items := append([]string(nil), batch.items...)
	deletedNotificationBatches.Unlock()

	if len(items) == 0 {
		return
	}
	var body strings.Builder
	fmt.Fprintf(&body,
		"🗑 <b>Удалены сообщения</b>\n"+
			"━━━━━━━━━━━━━━━\n"+
			"<b>Чат:</b> %s\n"+
			"<b>От:</b> %s\n\n",
		escapeHTML(batch.chatTitle),
		escapeHTML(key.senderName),
	)
	for i, item := range items {
		fmt.Fprintf(&body, "%d. %s\n", i+1, item)
	}
	fmt.Fprintf(&body, "\n<b>Всего удалено:</b> %d", len(items))

	for _, userID := range batch.recipients {
		sendLongNotification(context.Background(), batch.bot, userID, body.String())
	}
	log.Printf("sent batched deletion notification: chat_id=%d sender_id=%d count=%d", key.chatID, key.senderID, len(items))
}
