package main

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func handleCommandMessage(
	ctx context.Context,
	b *bot.Bot,
	msg *models.Message,
	store *MessageStore,
	access *AccessControl,
	webPublicURL string,
	webToken string,
) {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}

	// Persistent Telegram keyboard shortcuts. Keep slash commands available too.
	switch strings.TrimSpace(text) {
	case "📊 Статистика":
		text = "/stats"
	case "📁 Медиафайлы":
		text = "/media"
	case "🌐 Веб-панель":
		text = "/web"
	case "🏠 Главное меню":
		text = "/start"
	case "ℹ️ Что умеет бот?":
		text = "/about"
	default:
		if !strings.HasPrefix(text, "/") {
			return
		}
	}

	parts := strings.Fields(text)
	if len(parts) == 0 {
		return
	}

	userID := msg.From.ID
	isAdmin := access.IsAdmin(userID)
	canViewAll := access.IsPrimaryAdmin(userID)
	if err := store.UpsertSubscriber(ctx, userID, msg.From.Username, fullName(msg.From), isAdmin, userID); err != nil {
		log.Printf("failed to upsert subscriber %d: %v", userID, err)
	}
	command := normalizeCommand(parts[0])
	args := parts[1:]

	if command == "/start" {
		if isAdmin {
			sendNotification(ctx, b, userID, adminStartText())
		} else {
			sendNotification(ctx, b, userID, guestStartText())
		}
		return
	}

	if command == "/about" {
		sendNotification(ctx, b, userID, dialogKeeperAboutText())
		return
	}

	if command == "/languages" {
		showLanguagePicker(ctx, b, userID)
		return
	}

	if !canViewAll {
		if !access.IsAllowed(userID) {
			sendNotification(ctx, b, userID, guestRestrictedText())
			return
		}
		hasBusinessAccount, err := store.HasBusinessAccountForOwner(ctx, userID)
		if err != nil {
			log.Printf("failed to check business account for user %d: %v", userID, err)
			sendNotification(ctx, b, userID, guestRestrictedText())
			return
		}
		if !hasBusinessAccount {
			sendNotification(ctx, b, userID, guestRestrictedText())
			return
		}
	}

	switch command {
	case "/stats":
		handleStatsCommand(ctx, b, store, userID, canViewAll)
	case "/web":
		if !canViewAll {
			sendNotification(ctx, b, userID, guestRestrictedText())
			return
		}
		handleWebCommand(ctx, b, userID, webPublicURL, webToken)
	case "/chats":
		if len(args) == 0 {
			showConversationPicker(ctx, b, store, userID, canViewAll, "history")
		} else {
			handleChatsCommand(ctx, b, store, userID, args, canViewAll)
		}
	case "/history":
		if len(args) == 0 {
			showConversationPicker(ctx, b, store, userID, canViewAll, "history")
		} else {
			handleHistoryCommand(ctx, b, store, userID, args, canViewAll)
		}
	case "/media":
		if len(args) == 0 {
			showConversationPicker(ctx, b, store, userID, canViewAll, "media")
		} else {
			handleMediaCommand(ctx, b, store, userID, args, canViewAll)
		}
	default:
		sendNotification(
			ctx,
			b,
			userID,
			fmt.Sprintf("%s Неизвестная команда.", botStyle.Warn),
		)
	}
}

func handleWebCommand(
	ctx context.Context,
	b *bot.Bot,
	actorUserID int64,
	webPublicURL string,
	webToken string,
) {
	webPublicURL = strings.TrimSpace(webPublicURL)
	if webPublicURL == "" {
		sendNotification(
			ctx,
			b,
			actorUserID,
			fmt.Sprintf("%s WEB_PUBLIC_URL не задан. Добавь в .env: <code>http://localhost:8090</code>", botStyle.Warn),
		)
		return
	}

	if strings.TrimSpace(webToken) == "" {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Веб-панель отключена: не задан WEB_UI_TOKEN.", botStyle.Warn))
		return
	}

	link := webPublicURL
	parsed, err := url.Parse(webPublicURL)
	if err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Некорректный WEB_PUBLIC_URL.", botStyle.Warn))
		return
	}
	expiresAt := time.Now().Add(14 * 24 * time.Hour).Unix()
	q := parsed.Query()
	q.Set("uid", strconv.FormatInt(actorUserID, 10))
	q.Set("exp", strconv.FormatInt(expiresAt, 10))
	q.Set("sig", signWebSession(webToken, actorUserID, expiresAt))
	parsed.RawQuery = q.Encode()
	link = parsed.String()

	sendNotification(
		ctx,
		b,
		actorUserID,
		fmt.Sprintf("%s <b>Веб-интерфейс досье</b>\n<code>%s</code>", botStyle.Web, escapeHTML(link)),
	)
}

func handleStatsCommand(ctx context.Context, b *bot.Bot, store *MessageStore, actorUserID int64, isAdmin bool) {
	var messageCount int
	var err error
	if isAdmin {
		messageCount, err = store.Count(ctx)
	} else {
		messageCount, err = store.CountForOwner(ctx, actorUserID)
	}
	if err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Ошибка чтения статистики: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
		return
	}

	var conversationCount int
	if isAdmin {
		conversationCount, err = store.CountConversations(ctx)
	} else {
		conversationCount, err = store.CountConversationsForOwner(ctx, actorUserID)
	}
	if err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Ошибка чтения статистики: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
		return
	}

	sendNotification(
		ctx,
		b,
		actorUserID,
		fmt.Sprintf(
			"%s <b>СТАТИСТИКА АРХИВА</b>\n┏━━━━━━━━━━━━━━┓\n┃ Диалоги: <b>%d</b>\n┃ Сообщения: <b>%d</b>\n┗━━━━━━━━━━━━━━┛",
			botStyle.Stats,
			conversationCount,
			messageCount,
		),
	)
}

func handleChatsCommand(
	ctx context.Context,
	b *bot.Bot,
	store *MessageStore,
	actorUserID int64,
	args []string,
	isAdmin bool,
) {
	limit := 20
	if len(args) > 0 {
		parsed, err := strconv.Atoi(args[0])
		if err != nil || parsed <= 0 {
			sendNotification(ctx, b, actorUserID, "Использование: <code>/chats [limit]</code>")
			return
		}
		limit = parsed
	}

	var conversations []ConversationSummary
	var err error
	if isAdmin {
		conversations, err = store.ListConversations(ctx, limit)
	} else {
		conversations, err = store.ListConversationsForOwner(ctx, actorUserID, limit)
	}
	if err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Ошибка чтения диалогов: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
		return
	}
	if len(conversations) == 0 {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Диалогов в архиве пока нет.", botStyle.Chats))
		return
	}

	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("%s <b>АРХИВ ДИАЛОГОВ</b>\n", botStyle.Chats))
	builder.WriteString("────────────────────\n")
	builder.WriteString(fmt.Sprintf("<i>Найдено диалогов: %d</i>\n\n", len(conversations)))

	for _, conv := range conversations {
		builder.WriteString(fmt.Sprintf(
			"<b>◈ %s</b>  <code>#%d</code>\n"+
				"ID чата: <code>%d</code>\n"+
				"💬 <b>%d</b> сообщений   ·   📎 <b>%d</b> медиа\n"+
				"🕒 <code>%s</code>\n",
			escapeHTML(conv.ChatTitle),
			conv.ID,
			conv.ChatID,
			conv.MessageCount,
			conv.MediaCount,
			formatTimePtr(conv.LastMessageAt),
		))
		if conv.LastPreview != "" {
			builder.WriteString(fmt.Sprintf("<blockquote>%s</blockquote>\n", escapeHTML(conv.LastPreview)))
		}
		builder.WriteString(fmt.Sprintf(
			"<code>/history %d 30</code>  <code>/media %d 10</code>\n",
			conv.ID,
			conv.ID,
		))
		builder.WriteString("━━━━━━━━━━━━━━━\n")
	}

	sendLongNotification(ctx, b, actorUserID, builder.String())
}

func handleHistoryCommand(
 ctx context.Context, b *bot.Bot, store *MessageStore, actorUserID int64, args []string, isAdmin bool,
) {
 if len(args)==0 { sendNotification(ctx,b,actorUserID,"Выбери собеседника в разделе «Мои диалоги»."); return }
 conversationID,err:=strconv.ParseInt(args[0],10,64)
 if err!=nil||conversationID<=0 { sendNotification(ctx,b,actorUserID,"Не удалось определить собеседника."); return }
 limit:=50
 if len(args)>1 { if parsed,e:=strconv.Atoi(args[1]);e==nil&&parsed>0 {limit=parsed} }
 deletedOnly := len(args) > 2 && args[2] == "deleted"
 var conversation ConversationSummary
 var found bool
 if isAdmin { conversation,found,err=store.ConversationByID(ctx,conversationID) } else { conversation,found,err=store.ConversationByIDForOwner(ctx,conversationID,actorUserID) }
 if err!=nil {sendNotification(ctx,b,actorUserID,"Не удалось открыть события диалога.");return}
 if !found {sendNotification(ctx,b,actorUserID,"Диалог не найден.");return}
 var events []ConversationEvent
 if deletedOnly {
  if isAdmin { events,err=store.DeletedEventsByConversation(ctx,conversationID,limit) } else { events,err=store.DeletedEventsByConversationForOwner(ctx,conversationID,actorUserID,limit) }
 } else {
  if isAdmin {events,err=store.EventsByConversation(ctx,conversationID,limit)} else {events,err=store.EventsByConversationForOwner(ctx,conversationID,actorUserID,limit)}
 }
 if err!=nil {sendNotification(ctx,b,actorUserID,"Не удалось загрузить события.");return}
 if len(events)==0 {
  label := "событий"
  if deletedOnly { label = "удалённых сообщений" }
  sendNotification(ctx,b,actorUserID,fmt.Sprintf("В диалоге «%s» пока нет %s.",escapeHTML(conversation.ChatTitle),label));return
 }
 heading := "Полная история событий"
 if deletedOnly { heading = "Удалённые сообщения и медиа" }
 sendNotification(ctx,b,actorUserID,fmt.Sprintf("🗂 <b>%s</b>\n<i>%s · показано %d событий</i>",escapeHTML(conversation.ChatTitle),heading,len(events)))
 for _,event:=range events {
  label:=conversationEventLabel(event)
  actor:=strings.TrimSpace(event.ActorName)
  if actor=="" {actor="Неизвестный собеседник"}
  preview:=strings.TrimSpace(event.Text)
  if preview=="" {preview=strings.TrimSpace(event.Caption)}
  if preview=="" && event.MediaType!="" {preview=mediaTypeLabel(event.MediaType)}
  if preview=="" {preview="Открыть подробности события"}
  preview=strings.Join(strings.Fields(preview)," ")
  if len([]rune(preview))>90 {preview=string([]rune(preview)[:87])+"…"}
  card:=fmt.Sprintf("%s\n👤 %s\n<code>%s</code>\n%s",label,escapeHTML(strings.TrimPrefix(actor,"@")),event.OccurredAt.Local().Format("02.01.2006 · 15:04"),escapeHTML(preview))
  _,_=b.SendMessage(ctx,&bot.SendMessageParams{
   ChatID:actorUserID,
   Text:card,
   ParseMode:models.ParseModeHTML,
   ReplyMarkup:&models.InlineKeyboardMarkup{InlineKeyboard:[][]models.InlineKeyboardButton{{{Text:"Показать →",CallbackData:fmt.Sprintf("dialogspy:event:%d:%d",conversationID,event.EventID)}}}},
  })
 }
}

func conversationEventLabel(event ConversationEvent) string {
 switch event.EventType {
 case "edited":
  if event.MediaType!="" {return "✏️ Изменено · "+mediaTypeLabel(event.MediaType)}
  return "✏️ Изменено сообщение"
 case "deleted":
  if event.MediaType!="" {return "🗑 Удалено · "+mediaTypeLabel(event.MediaType)}
  return "🗑 Удалено сообщение"
 case "reply_backup":
  if event.MediaType!="" {return "💾 Сохранено по ответу · "+mediaTypeLabel(event.MediaType)}
  return "💾 Сохранение по ответу"
 default:
  if event.MediaType!="" {return "📎 Новое сообщение · "+mediaTypeLabel(event.MediaType)}
  return "💬 Новое сообщение"
 }
}

func showConversationEvent(ctx context.Context,b *bot.Bot,store *MessageStore,actorUserID,conversationID,eventID int64,isAdmin bool) {
 event,found,err:=store.EventByID(ctx,conversationID,eventID,actorUserID,isAdmin)
 if err!=nil || !found {sendNotification(ctx,b,actorUserID,"Событие не найдено или у вас нет доступа.");return}
 actor:=strings.TrimSpace(event.ActorName)
 if actor=="" {actor="Неизвестный собеседник"}
  header:=fmt.Sprintf("%s\n👤 %s\n<code>ID: %d</code>",escapeHTML(conversationEventLabel(event)),escapeHTML(strings.TrimPrefix(actor,"@")),event.MessageID)
 content:=strings.TrimSpace(event.Text)
 if content=="" {content=strings.TrimSpace(event.Caption)}
 if event.EventType=="edited" {
  revisions,revErr:=store.RevisionsByConversation(ctx,conversationID)
  if revErr==nil {
   if items,ok:=revisions[event.MessageID];ok {
    currentIndex:=-1
    for i,item:=range items {if item.EventType=="edited" && item.OccurredAt.Equal(event.OccurredAt) {currentIndex=i}}
    if currentIndex>0 {
     oldText:=strings.TrimSpace(items[currentIndex-1].Text);if oldText=="" {oldText=strings.TrimSpace(items[currentIndex-1].Caption)};if oldText=="" {oldText="Без текста"}
     newText:=strings.TrimSpace(items[currentIndex].Text);if newText=="" {newText=strings.TrimSpace(items[currentIndex].Caption)};if newText=="" {newText="Без текста"}
     header+="\n\n<b>Old:</b>\n<blockquote>"+escapeHTML(oldText)+"</blockquote>\n\n<b>New:</b>\n<blockquote>"+escapeHTML(newText)+"</blockquote>"
     sendLongNotification(ctx,b,actorUserID,header)
     return
    }
   }
  }
 }
 if event.MediaType!="" && (event.MediaFileID!="" || len(event.MediaBytes)>0) {
  media:=StoredMessage{MediaType:event.MediaType,MediaFileID:event.MediaFileID,MediaFilename:event.MediaFilename,MediaMIME:event.MediaMIME,MediaBytes:event.MediaBytes,Caption:event.Caption}
  if err:=sendStoredMedia(ctx,b,actorUserID,media,header);err!=nil {sendNotification(ctx,b,actorUserID,header+"\n⚠️ Не удалось открыть сохранённое медиа: "+escapeHTML(err.Error()))}
  return
 }
 if content!="" {header+="\n\n<blockquote>"+escapeHTML(content)+"</blockquote>"} else {header+="\n\n<i>Текст или медиа не были сохранены.</i>"}
 sendLongNotification(ctx,b,actorUserID,header)
}
func handleMediaCommand(
	ctx context.Context,
	b *bot.Bot,
	store *MessageStore,
	actorUserID int64,
	args []string,
	isAdmin bool,
) {
	if len(args) == 0 {
		sendNotification(ctx, b, actorUserID, "Использование: <code>/media &lt;conversation_id&gt; [limit]</code>")
		return
	}

	conversationID, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || conversationID <= 0 {
		sendNotification(ctx, b, actorUserID, "conversation_id должен быть положительным числом")
		return
	}

	limit := 10
	if len(args) > 1 {
		parsed, err := strconv.Atoi(args[1])
		if err != nil || parsed <= 0 {
			sendNotification(ctx, b, actorUserID, "limit должен быть положительным числом")
			return
		}
		limit = parsed
	}

	var conversation ConversationSummary
	var found bool
	if isAdmin {
		conversation, found, err = store.ConversationByID(ctx, conversationID)
	} else {
		conversation, found, err = store.ConversationByIDForOwner(ctx, conversationID, actorUserID)
	}
	if err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Ошибка чтения диалога: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
		return
	}
	if !found {
		sendNotification(ctx, b, actorUserID, "Диалог не найден")
		return
	}

	var items []StoredMessage
	if isAdmin {
		items, err = store.MediaByConversation(ctx, conversationID, limit)
	} else {
		items, err = store.MediaByConversationForOwner(ctx, conversationID, actorUserID, limit)
	}
	if err != nil {
		sendNotification(ctx, b, actorUserID, fmt.Sprintf("%s Ошибка чтения медиа: <code>%s</code>", botStyle.Warn, escapeHTML(err.Error())))
		return
	}
	if len(items) == 0 {
		sendNotification(ctx, b, actorUserID, "В этом диалоге нет медиа")
		return
	}

	sendNotification(
		ctx,
		b,
		actorUserID,
		fmt.Sprintf(
			"%s <b>Медиа архив #%d</b> %s\nПоказано: <b>%d</b>",
			botStyle.Media,
			conversation.ID,
			escapeHTML(conversation.ChatTitle),
			len(items),
		),
	)

	for _, item := range items {
		prefix := fmt.Sprintf(
			"<b>#%d</b> • <code>#%d</code>\n<code>%s</code> • %s",
			conversation.ID,
			item.MessageID,
			item.MessageDate.Local().Format("02.01.2006 15:04"),
			escapeHTML(storedSender(item)),
		)

		if err := sendStoredMedia(ctx, b, actorUserID, item, prefix); err != nil {
			sendNotification(
				ctx,
				b,
				actorUserID,
				fmt.Sprintf(
					"%s Ошибка отправки медиа #<code>%d</code>: <code>%s</code>",
					botStyle.Warn,
					item.MessageID,
					escapeHTML(err.Error()),
				),
			)
		}
	}
}

func adminStartText() string {
	return strings.TrimSpace(fmt.Sprintf(
		`%s <b>DialogSpy · Control Center</b>
────────────────────
%s Администраторский доступ активен.

Открой /help, чтобы посмотреть команды управления архивом.`,
		botStyle.Shield,
		botStyle.Check,
	))
}

func guestStartText() string {
	return strings.TrimSpace(fmt.Sprintf(
		`%s <b>Добро пожаловать в DialogKeeper!</b>

Сохраняйте историю бизнес-диалогов и медиа, а также узнавайте об изменениях и удалениях сообщений.

%s Подключите Telegram Business — и бот будет отслеживать события, даже когда вы оффлайн.

Ниже — две короткие демонстрации:
✏️ Изменение сообщения
🗑 Удаление сообщения

Команды и возможности доступны в /help.`,
		botStyle.Hello,
		botStyle.Lock,
	))
}

func guestRestrictedText() string {
	return fmt.Sprintf(
		`%s <b>Доступ пока не открыт</b>

Этот Telegram ID ещё не добавлен в список разрешённых пользователей. Обратись к администратору DialogSpy.`,
		botStyle.Lock,
	)
}

func guestHelpText() string {
	return strings.TrimSpace(fmt.Sprintf(
		`%s <b>ВАШ АРХИВ · КОМАНДЫ</b>
────────────────────
<code>/start</code> - статус доступа
<code>/help</code> - список команд
<code>/stats</code> - статистика вашего архива
<code>/chats [limit]</code> - ваши диалоги
<code>/history &lt;conversation_id&gt; [limit]</code> - история вашего диалога
<code>/media &lt;conversation_id&gt; [limit]</code> - медиа вашего диалога

Доступны только Business-подключения, принадлежащие вашему Telegram-аккаунту.`,
		botStyle.Spark,
	))
}

func adminHelpText() string {
	return strings.TrimSpace(fmt.Sprintf(
		`%s <b>CONTROL CENTER · КОМАНДЫ</b>
────────────────────
<code>/start</code> - приветствие и статус доступа
<code>/stats</code> - общая статистика БД
<code>/web</code> - ссылка на веб-интерфейс
<code>/chats [limit]</code> - список диалогов
<code>/history &lt;conversation_id&gt; [limit]</code> - история сообщений
<code>/media &lt;conversation_id&gt; [limit]</code> - последние фото/видео/файлы

Пример:
<code>/chats 20</code>
<code>/history 3 50</code>
<code>/media 3 10</code>`,
		botStyle.Spark,
	))
}

func normalizeCommand(raw string) string {
	cmd := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.Index(cmd, "@"); i > 0 {
		cmd = cmd[:i]
	}
	return cmd
}

func storedSender(item StoredMessage) string {
	if item.IsOwner {
		return "Вы"
	}
	if item.FromUsername != "" {
		return "@" + item.FromUsername
	}
	if item.FromName != "" {
		return item.FromName
	}
	if item.FromUserID != 0 {
		return fmt.Sprintf("User %d", item.FromUserID)
	}
	return "Unknown"
}

func formatTimePtr(t *time.Time) string {
	if t == nil {
		return "n/a"
	}
	return t.Local().Format("02.01.2006 15:04")
}


func dialogKeeperAboutText() string {
	return "<b>ℹ️ Что умеет DialogKeeper?</b>\n\n" +
		"DialogKeeper помогает сохранять важные события в ваших Telegram Business-диалогах.\n\n" +
		"✏️ <b>Изменение сообщений</b> — бот фиксирует отредактированное сообщение и сохраняет предыдущую и новую версии, чтобы можно было посмотреть, что именно изменилось.\n\n" +
		"🗑 <b>Удаление сообщений</b> — бот сохраняет содержимое удалённого сообщения и присылает отдельное уведомление. По кнопке «Показать» можно открыть сохранённые данные.\n\n" +
		"🗂 <b>Архив</b> — позволяет просматривать историю событий, удалённые сообщения и сохранённые вложения по собеседникам.\n\n" +
		"🌐 <b>Веб-панель</b> — дополнительный интерфейс для работы с архивом.\n\n" +
		"Бот продолжает работать, даже когда вы оффлайн.\n\n" +
		"<i>Демонстрационные видео изменения и удаления сообщений будут добавлены отдельно.</i>"
}

func registerBotCommands(ctx context.Context, b *bot.Bot) {
	for _, language := range []string{"ru", "en"} {
		_, err := b.SetMyCommands(ctx, &bot.SetMyCommandsParams{
			Commands: languageBotCommands(language),
			Scope: &models.BotCommandScopeAllPrivateChats{},
			LanguageCode: language,
		})
		if err != nil {
			log.Printf("failed to register %s bot commands: %v", language, err)
		}
	}
	_, err := b.SetMyCommands(ctx, &bot.SetMyCommandsParams{
		Commands: languageBotCommands("en"),
		Scope: &models.BotCommandScopeAllPrivateChats{},
	})
	if err != nil {
		log.Printf("failed to register default bot commands: %v", err)
	}
}

func languageBotCommands(language string) []models.BotCommand {
	if language == "ru" {
		return []models.BotCommand{
			{Command: "start", Description: "Запустить бота"},
			{Command: "languages", Description: "Выбрать язык"},
			{Command: "stats", Description: "Статистика диалогов"},
			{Command: "history", Description: "История сообщений"},
		}
	}
	return []models.BotCommand{
		{Command: "start", Description: "Start the bot"},
		{Command: "languages", Description: "Change language"},
		{Command: "stats", Description: "View chat statistics"},
		{Command: "history", Description: "View message history"},
	}
}

func showLanguagePicker(ctx context.Context, b *bot.Bot, userID int64) {
	_, _ = b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: userID,
		Text: translateBotText(userID, "Выберите язык меню команд:"),
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{
			{{Text: translateBotText(userID, "🇷🇺 Русский"), CallbackData: "dialogspy:language:ru"}},
			{{Text: translateBotText(userID, "🇬🇧 English"), CallbackData: "dialogspy:language:en"}},
		}},
	})
}

func setUserCommandLanguage(ctx context.Context, b *bot.Bot, store *MessageStore, userID int64, language string) {
	if language != "ru" && language != "en" {
		return
	}
	if err := persistUserLanguage(ctx, store, userID, language); err != nil {
		log.Printf("failed to persist language for user %d: %v", userID, err)
		sendNotification(ctx, b, userID, "Не удалось изменить язык меню команд.")
		return
	}
	_, err := b.SetMyCommands(ctx, &bot.SetMyCommandsParams{
		Commands: languageBotCommands(language),
		Scope: &models.BotCommandScopeChat{ChatID: userID},
	})
	if err != nil {
		log.Printf("failed to set command language for user %d: %v", userID, err)
		sendNotification(ctx, b, userID, "Не удалось изменить язык меню команд.")
		return
	}
	if language == "ru" {
		sendNotification(ctx, b, userID, "Язык меню команд установлен: русский.")
	} else {
		sendNotification(ctx, b, userID, "Command menu language set to English.")
	}
}
