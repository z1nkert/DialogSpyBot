package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

// Send one notification for every deleted message. Telegram may report several
// message IDs in a single update; each archived message still gets its own alert.
func queueDeletedMessageNotification(b *bot.Bot, recipients []int64, chatTitle string, msg StoredMessage, eventID int64) {
	if b == nil || len(recipients) == 0 {
		return
	}

	message := fmt.Sprintf(
		"🗑️ Удалено сообщение\n<b>Чат:</b> %s",
		escapeHTML(chatTitle),
	)

	for _, userID := range recipients {
		params := &bot.SendMessageParams{ChatID:userID, Text:translateBotText(userID, message), ParseMode:models.ParseModeHTML}
		if eventID > 0 && (strings.TrimSpace(msg.Text) != "" || strings.TrimSpace(msg.Caption) != "" || (msg.MediaType != "" && (len(msg.MediaBytes)>0 || msg.MediaFileID != ""))) {
			params.ReplyMarkup = &models.InlineKeyboardMarkup{InlineKeyboard:[][]models.InlineKeyboardButton{{{Text:translateBotText(userID, "Показать →"),CallbackData:fmt.Sprintf("dialogspy:event:%d:%d",msg.ConversationID,eventID)}}}}
		}
		if _,err:=b.SendMessage(context.Background(),params);err!=nil {log.Printf("send deletion notification failed: %v",err)}
	}
	log.Printf("sent individual deletion notification: chat_id=%d sender_id=%d message_id=%d", msg.ChatID, msg.FromUserID, msg.MessageID)
}

func notifySavedEvent(ctx context.Context,b *bot.Bot,recipients []int64,message string,conversationID,eventID int64,hasSavedContent bool) {
 for _,userID:=range recipients {
  params:=&bot.SendMessageParams{ChatID:userID,Text:translateBotText(userID,message),ParseMode:models.ParseModeHTML}
  if hasSavedContent && conversationID>0 && eventID>0 {
   params.ReplyMarkup=&models.InlineKeyboardMarkup{InlineKeyboard:[][]models.InlineKeyboardButton{{{Text:translateBotText(userID, "Показать →"),CallbackData:fmt.Sprintf("dialogspy:event:%d:%d",conversationID,eventID)}}}}
  }
  if _,err:=b.SendMessage(ctx,params);err!=nil {log.Printf("send event notification failed: %v",err)}
 }
}
