package main
import (
 "context"
 "fmt"
 "strconv"
 "strings"
 "sync"
 "time"
 "github.com/go-telegram/bot"
 "github.com/go-telegram/bot/models"
)
type pickerState struct { mode, query, scope string }
var pickerMu sync.Mutex
var pickerStates = map[int64]pickerState{}
func renderPicker(ctx context.Context, b *bot.Bot, store *MessageStore, userID int64, admin bool, mode, query, scope string, page int) {
	const pageSize = 5
	var list []ConversationSummary
	var err error
	if admin {
		list, err = store.ListConversations(ctx, 500)
	} else {
		list, err = store.ListConversationsForOwner(ctx, userID, 500)
	}
	if err != nil {
		sendNotification(ctx, b, userID, "Не удалось загрузить собеседников.")
		return
	}

	query = strings.TrimPrefix(strings.TrimSpace(query), "@")
	if query != "" {
		filtered := make([]ConversationSummary, 0)
		for _, c := range list {
			if strings.Contains(strings.ToLower(c.ChatUsername), strings.ToLower(query)) ||
				strings.Contains(strings.ToLower(c.ChatTitle), strings.ToLower(query)) {
				filtered = append(filtered, c)
			}
		}
		list = filtered
	}

	title := "Выберите собеседника — история"
	if mode == "media" {
		title = "Выберите собеседника — медиа"
	}
	if query != "" {
		title += "\n🔎 Поиск: " + escapeHTML(query)
	}

	// Separate current-week activity from the full conversation archive.
	var recent, older []ConversationSummary
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	daysSinceMonday := (int(today.Weekday()) + 6) % 7
	weekStart := today.AddDate(0, 0, -daysSinceMonday)
	for _, c := range list {
		if c.LastMessageAt != nil && !c.LastMessageAt.Before(weekStart) {
			recent = append(recent, c)
		} else {
			older = append(older, c)
		}
	}
	if query != "" {
		recent = list
		older = nil
		scope = "all"
	}
	if scope != "all" { scope = "week" }
	if mode == "media" { scope = "all" }

	recentPages := (len(recent) + pageSize - 1) / pageSize
	olderPages := (len(older) + pageSize - 1) / pageSize
	totalPages := recentPages
	if scope == "all" { totalPages += olderPages }
	if totalPages == 0 && mode == "history" && scope == "week" { totalPages = 1 }
	if totalPages == 0 {
		_, _ = b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: userID,
			Text: title + "\nНичего не найдено.",
			ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{
				{{Text: "🔎 Новый поиск", CallbackData: "dialogspy:search:" + mode}},
				{{Text: "↩️ Все собеседники", CallbackData: "dialogspy:reset:" + mode}},
			}},
		})
		return
	}
	if page < 0 {
		page = 0
	}
	if page >= totalPages {
		page = totalPages - 1
	}

	var pageItems []ConversationSummary
	var first int
	sectionTitle := ""
	if query != "" {
		first = page * pageSize
		last := first + pageSize
		if last > len(recent) {
			last = len(recent)
		}
		pageItems = recent[first:last]
	} else if scope == "week" {
		first = page * pageSize
		last := first + pageSize
		if last > len(recent) { last = len(recent) }
		pageItems = recent[first:last]
		sectionTitle = "🗓️ Активные на этой неделе"
	} else if page < recentPages {
		first = page * pageSize
		last := first + pageSize
		if last > len(recent) { last = len(recent) }
		pageItems = recent[first:last]
		sectionTitle = "🗓️ Активные на этой неделе"
	} else {
		olderPage := page - recentPages
		first = len(recent) + olderPage*pageSize
		last := olderPage*pageSize + pageSize
		if last > len(older) { last = len(older) }
		pageItems = older[olderPage*pageSize:last]
		sectionTitle = "📂 Более ранние чаты"
	}

	rows := make([][]models.InlineKeyboardButton, 0, pageSize+4)
	if mode == "history" && query == "" {
		weekLabel := fmt.Sprintf("🗓️ Неделя · %d", len(recent))
		allLabel := fmt.Sprintf("📂 Все · %d", len(list))
		if scope == "week" { weekLabel = "✓ " + weekLabel } else { allLabel = "✓ " + allLabel }
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: translateBotText(userID, weekLabel), CallbackData: "dialogspy:scope:history:week"},
			{Text: translateBotText(userID, allLabel), CallbackData: "dialogspy:scope:history:all"},
		})
	}
	for _, conv := range pageItems {
		name := strings.TrimSpace(conv.ChatTitle)
		if name == "" {
			name = "Собеседник"
		}
		username := strings.TrimPrefix(strings.TrimSpace(conv.ChatUsername), "@")
		if username != "" && !strings.EqualFold(strings.TrimSpace(conv.ChatTitle), username) {
			name += " · @" + username
		}
		if len([]rune(name)) > 58 {
			name = string([]rune(name)[:55]) + "…"
		}
		rows = append(rows, []models.InlineKeyboardButton{{
			Text: name,
			CallbackData: fmt.Sprintf("dialogspy:open:%d", conv.ID),
		}})
	}

	nav := []models.InlineKeyboardButton{}
	if page > 0 {
		nav = append(nav, models.InlineKeyboardButton{
			Text: translateBotText(userID, "⬅️ Назад"),
			CallbackData: fmt.Sprintf("dialogspy:page:%s:%d", mode, page-1),
		})
	}
	if page < totalPages-1 {
		nav = append(nav, models.InlineKeyboardButton{
			Text: translateBotText(userID, "➡️ Далее"),
			CallbackData: fmt.Sprintf("dialogspy:page:%s:%d", mode, page+1),
		})
	}
	if len(nav) > 0 {
		rows = append(rows, nav)
	}
	rows = append(rows, []models.InlineKeyboardButton{{
		Text: translateBotText(userID, "🔎 Поиск по username / имени"),
		CallbackData: "dialogspy:search:" + mode,
	}})
	if query != "" {
		rows = append(rows, []models.InlineKeyboardButton{{
			Text: translateBotText(userID, "↩️ Сбросить поиск"),
			CallbackData: "dialogspy:reset:" + mode,
		}})
	}

	displayTitle := title
	if sectionTitle != "" {
		displayTitle += "\n" + sectionTitle
	}
	lastDisplayed := first + len(pageItems)
	totalItems := len(list)
	if query == "" && mode == "history" && scope == "week" { totalItems = len(recent) }
	var messageText string
	if totalItems == 0 {
		messageText = translateBotText(userID, displayTitle+"\n\nНа этой неделе пока нет активных диалогов.")
	} else {
		messageText = translateBotText(userID, fmt.Sprintf("%s\n\nПоказаны %d–%d из %d собеседников\nСтраница %d из %d",
			displayTitle, first+1, lastDisplayed, totalItems, page+1, totalPages))
	}
	_, _ = b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: userID,
		Text: messageText,
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	})
}
func beginPickerSearch(ctx context.Context,b *bot.Bot,userID int64,mode string){pickerMu.Lock();pickerStates[userID]=pickerState{mode:mode,scope:"week"};pickerMu.Unlock();_,_=b.SendMessage(ctx,&bot.SendMessageParams{ChatID:userID,Text:translateBotText(userID, "Отправь username (можно без @) или часть имени. Для отмены отправь /cancel.")})}
func handlePickerSearchText(ctx context.Context,b *bot.Bot,msg *models.Message,store *MessageStore,access *AccessControl)bool{
 if msg==nil||msg.From==nil||msg.Text==""{return false};uid:=msg.From.ID;incoming:=strings.TrimSpace(msg.Text)
 // Persistent keyboard shortcuts and slash commands must never be swallowed as search terms.
 if (strings.HasPrefix(incoming,"/") && incoming!="/cancel") || incoming=="💬 Мои диалоги" || incoming=="📊 Статистика" || incoming=="📁 Медиафайлы" || incoming=="🌐 Веб-панель" || incoming=="⚙️ Помощь" || incoming=="🏠 Главное меню" {
  pickerMu.Lock();delete(pickerStates,uid);pickerMu.Unlock()
  return false
 }
 pickerMu.Lock();st,ok:=pickerStates[uid];if ok{delete(pickerStates,uid)};pickerMu.Unlock();if !ok{return false}
 if incoming=="/cancel"{sendNotification(ctx,b,uid,"Поиск отменён.");return true};if !access.IsAllowed(uid){sendNotification(ctx,b,uid,guestRestrictedText());return true}
 pickerMu.Lock();pickerStates[uid]=pickerState{mode:st.mode,query:strings.TrimPrefix(strings.TrimSpace(msg.Text),"@")};pickerMu.Unlock()
 renderPicker(ctx,b,store,uid,access.IsPrimaryAdmin(uid),st.mode,msg.Text,"all",0);return true
}
func handlePagedPickerCallback(ctx context.Context,b *bot.Bot,u *models.Update,store *MessageStore,access *AccessControl){
 if u==nil||u.CallbackQuery==nil{return};q:=u.CallbackQuery;_,_=b.AnswerCallbackQuery(ctx,&bot.AnswerCallbackQueryParams{CallbackQueryID:q.ID});uid:=q.From.ID
 p:=strings.Split(q.Data,":")
 if len(p)==3 && p[0]=="dialogspy" && p[1]=="language" {
  setUserCommandLanguage(ctx,b,store,uid,p[2])
  return
 }
 if !access.IsAllowed(uid){sendNotification(ctx,b,uid,guestRestrictedText());return};if len(p)<3||p[0]!="dialogspy"{return};admin:=access.IsPrimaryAdmin(uid)
 switch p[1]{
 case "search":beginPickerSearch(ctx,b,uid,p[2])
 case "reset":pickerMu.Lock();pickerStates[uid]=pickerState{mode:p[2],scope:"week"};pickerMu.Unlock();renderPicker(ctx,b,store,uid,admin,p[2],"","week",0)
 case "page":if len(p)!=4{return};n,e:=strconv.Atoi(p[3]);if e!=nil{return};pickerMu.Lock();st:=pickerStates[uid];pickerMu.Unlock();renderPicker(ctx,b,store,uid,admin,p[2],st.query,st.scope,n)
 case "scope":
  if len(p)!=4 || p[2]!="history" || (p[3]!="week" && p[3]!="all") { return }
  pickerMu.Lock();pickerStates[uid]=pickerState{mode:"history",scope:p[3]};pickerMu.Unlock()
  renderPicker(ctx,b,store,uid,admin,"history","",p[3],0)
 case "open":
  if len(p)!=3{return};id,e:=strconv.ParseInt(p[2],10,64);if e!=nil||id<=0{return};showConversationActions(ctx,b,store,uid,id,admin)
 case "action":
  if len(p)!=4{return};id,e:=strconv.ParseInt(p[3],10,64);if e!=nil||id<=0{return}
  switch p[2] {
  case "history": handleHistoryCommand(ctx,b,store,uid,[]string{strconv.FormatInt(id,10),"30"},admin)
  case "deleted": handleHistoryCommand(ctx,b,store,uid,[]string{strconv.FormatInt(id,10),"50","deleted"},admin)
  case "photo","video","voice","file","other": showMediaPicker(ctx,b,store,uid,id,admin,p[2])
  }
 case "event":
  if len(p)!=4{return}
  conversationID,err:=strconv.ParseInt(p[2],10,64);if err!=nil||conversationID<=0{return}
  eventID,err:=strconv.ParseInt(p[3],10,64);if err!=nil||eventID<=0{return}
  showConversationEvent(ctx,b,store,uid,conversationID,eventID,admin)
 case "mediaitem":
  if len(p)!=4{return};id,e:=strconv.ParseInt(p[2],10,64);if e!=nil||id<=0{return};mid,e:=strconv.Atoi(p[3]);if e==nil&&mid>0{sendSelectedMedia(ctx,b,store,uid,id,mid,admin)}
 }
}
