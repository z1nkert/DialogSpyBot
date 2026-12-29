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
	senderUsername       string
}

type deletedNotificationBatch struct {
	bot         *bot.Bot
	recipients  []int64
	chatTitle   string
	count       int
	occurredAt  time.Time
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

	sender := strings.TrimSpace(msg.FromName)
	if sender == "" {
		sender = strings.TrimSpace(storedSender(msg))
	}
	if sender == "" {
		sender = "Неизвестный отправитель"
	}
	key := deletedNotificationKey{
		businessConnectionID: msg.BusinessConnectionID,
		chatID:               msg.ChatID,
		senderID:             msg.FromUserID,
		senderName:           sender,
		senderUsername:       msg.FromUsername,
	}

	deletedNotificationBatches.Lock()
	batch := deletedNotificationBatches.items[key]
	if batch == nil {
		batch = &deletedNotificationBatch{
			bot:        b,
			recipients: append([]int64(nil), recipients...),
			chatTitle:  chatTitle,
			occurredAt: time.Now(),
		}
		deletedNotificationBatches.items[key] = batch
	}
	batch.count++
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
	count := batch.count
	deletedNotificationBatches.Unlock()

	if count == 0 {
		return
	}
	actor := formatEventActor(key.senderName, key.senderUsername, key.senderID)
	countLabel := fmt.Sprintf("%d", count)
	word := "сообщений"
	if count == 1 {
		countLabel = "1️⃣"
		word = "сообщение"
	}
	occurredAt := batch.occurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now()
	}
	message := fmt.Sprintf(
		"%s удалил(а) %s %s 🗑️\\n<code>%s</code>",
		actor,
		countLabel,
		word,
		occurredAt.Local().Format("02.01.2006 15:04"),
	)

	for _, userID := range batch.recipients {
		sendNotification(context.Background(), batch.bot, userID, message)
	}
	log.Printf("sent batched deletion notification: chat_id=%d sender_id=%d count=%d", key.chatID, key.senderID, count)
}
