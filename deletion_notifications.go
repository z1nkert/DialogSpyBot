package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/go-telegram/bot"
)

// Send one notification for every deleted message. Telegram may report several
// message IDs in a single update; each archived message still gets its own alert.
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

	actor := formatEventActor(sender, msg.FromUsername, msg.FromUserID)
	occurredAt := time.Now()
	message := fmt.Sprintf(
		"%s удалил(а) сообщение 🗑️\n<b>Чат:</b> %s\n<code>%s</code>",
		actor,
		escapeHTML(chatTitle),
		occurredAt.Local().Format("02.01.2006 15:04:05"),
	)

	for _, userID := range recipients {
		sendNotification(context.Background(), b, userID, message)
	}
	log.Printf("sent individual deletion notification: chat_id=%d sender_id=%d message_id=%d", msg.ChatID, msg.FromUserID, msg.MessageID)
}
