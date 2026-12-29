package main
import (
 "context"
 "fmt"
 "strconv"
 "strings"
 "sync"
 "github.com/go-telegram/bot"
 "github.com/go-telegram/bot/models"
)
type pickerState struct { mode, query string }
var pickerMu sync.Mutex
var pickerStates = map[int64]pickerState{}
func renderPicker(ctx context.Context,b *bot.Bot,store *MessageStore,userID int64,admin bool,mode,query string,page int) {
 var list []ConversationSummary; var err error
 if admin { list,err=store.ListConversations(ctx,500) } else { list,err=store.ListConversationsForOwner(ctx,userID,500) }
 if err!=nil { sendNotification(ctx,b,userID,"Не удалось загрузить собеседников."); return }
 query=strings.TrimPrefix(strings.TrimSpace(query),"@")
 if query!="" { out:=[]ConversationSummary{}; for _,c:=range list { if strings.Contains(strings.ToLower(c.ChatUsername),strings.ToLower(query))||strings.Contains(strings.ToLower(c.ChatTitle),strings.ToLower(query)){out=append(out,c)} }; list=out }
 title:="Выбор собеседника · история"; if mode=="media"{title="Выбор собеседника · медиа"}; if query!=""{title+=" · поиск "+escapeHTML(query)}
 if len(list)==0 { _,_=b.SendMessage(ctx,&bot.SendMessageParams{ChatID:userID,Text:title+"\nНичего не найдено.",ReplyMarkup:&models.InlineKeyboardMarkup{InlineKeyboard:[][]models.InlineKeyboardButton{{{Text:"🔎 Новый поиск",CallbackData:"dialogspy:search:"+mode}},{{Text:"↩️ Все",CallbackData:"dialogspy:reset:"+mode}}}}}); return }
 if page<0{page=0}; if page>=len(list){page=len(list)-1}; c:=list[page]
 name:=strings.TrimSpace(c.ChatTitle); if name==""{name="Собеседник"}
 card:=fmt.Sprintf("%s\n\n👤 <b>%s</b>",title,escapeHTML(name)); if c.ChatUsername!=""{card+=fmt.Sprintf("\n🔗 <code>@%s</code>",escapeHTML(strings.TrimPrefix(c.ChatUsername,"@")))}
 card+=fmt.Sprintf("\n\n💬 Сообщений: <b>%d</b> · 📎 Медиа: <b>%d</b>\nСтраница <b>%d из %d</b>",c.MessageCount,c.MediaCount,page+1,len(list))
 action:="Открыть историю";if mode=="media"{action="Открыть медиа"}
 rows:=[][]models.InlineKeyboardButton{{{Text:action,CallbackData:fmt.Sprintf("dialogspy:%s:%d",mode,c.ID)}}}
 nav:=[]models.InlineKeyboardButton{};if page>0{nav=append(nav,models.InlineKeyboardButton{Text:"⬅️ Назад",CallbackData:fmt.Sprintf("dialogspy:page:%s:%d",mode,page-1)})};if page<len(list)-1{nav=append(nav,models.InlineKeyboardButton{Text:"➡️ Далее",CallbackData:fmt.Sprintf("dialogspy:page:%s:%d",mode,page+1)})};if len(nav)>0{rows=append(rows,nav)}
 rows=append(rows,[]models.InlineKeyboardButton{{Text:"🔎 Поиск по username / имени",CallbackData:"dialogspy:search:"+mode}})
 if query!=""{rows=append(rows,[]models.InlineKeyboardButton{{Text:"↩️ Сбросить поиск",CallbackData:"dialogspy:reset:"+mode}})}
 _,_=b.SendMessage(ctx,&bot.SendMessageParams{ChatID:userID,Text:card,ParseMode:models.ParseModeHTML,ReplyMarkup:&models.InlineKeyboardMarkup{InlineKeyboard:rows}})
}
func beginPickerSearch(ctx context.Context,b *bot.Bot,userID int64,mode string){pickerMu.Lock();pickerStates[userID]=pickerState{mode:mode};pickerMu.Unlock();_,_=b.SendMessage(ctx,&bot.SendMessageParams{ChatID:userID,Text:"Отправь username (можно без @) или часть имени. Для отмены отправь /cancel."})}
func handlePickerSearchText(ctx context.Context,b *bot.Bot,msg *models.Message,store *MessageStore,access *AccessControl)bool{
 if msg==nil||msg.From==nil||msg.Text==""{return false};uid:=msg.From.ID;pickerMu.Lock();st,ok:=pickerStates[uid];if ok{delete(pickerStates,uid)};pickerMu.Unlock();if !ok{return false}
 if strings.TrimSpace(msg.Text)=="/cancel"{sendNotification(ctx,b,uid,"Поиск отменён.");return true};if !access.IsAllowed(uid){sendNotification(ctx,b,uid,guestRestrictedText());return true}
 pickerMu.Lock();pickerStates[uid]=pickerState{mode:st.mode,query:strings.TrimPrefix(strings.TrimSpace(msg.Text),"@")};pickerMu.Unlock()
 renderPicker(ctx,b,store,uid,access.IsAdmin(uid),st.mode,msg.Text,0);return true
}
func handlePagedPickerCallback(ctx context.Context,b *bot.Bot,u *models.Update,store *MessageStore,access *AccessControl){
 if u==nil||u.CallbackQuery==nil{return};q:=u.CallbackQuery;_,_=b.AnswerCallbackQuery(ctx,&bot.AnswerCallbackQueryParams{CallbackQueryID:q.ID});uid:=q.From.ID
 if !access.IsAllowed(uid){sendNotification(ctx,b,uid,guestRestrictedText());return};p:=strings.Split(q.Data,":");if len(p)<3||p[0]!="dialogspy"{return};admin:=access.IsAdmin(uid)
 switch p[1]{
 case "search":beginPickerSearch(ctx,b,uid,p[2])
 case "reset":pickerMu.Lock();pickerStates[uid]=pickerState{mode:p[2]};pickerMu.Unlock();renderPicker(ctx,b,store,uid,admin,p[2],"",0)
 case "page":if len(p)!=4{return};n,e:=strconv.Atoi(p[3]);if e!=nil{return};pickerMu.Lock();st:=pickerStates[uid];pickerMu.Unlock();renderPicker(ctx,b,store,uid,admin,p[2],st.query,n)
 case "history","media","mediaitem":
  if (p[1]=="mediaitem"&&len(p)!=4)||(p[1]!="mediaitem"&&len(p)!=3){return};id,e:=strconv.ParseInt(p[2],10,64);if e!=nil||id<=0{return}
  if p[1]=="history"{handleHistoryCommand(ctx,b,store,uid,[]string{strconv.FormatInt(id,10),"30"},admin)}else if p[1]=="media"{showMediaPicker(ctx,b,store,uid,id,admin)}else{mid,e:=strconv.Atoi(p[3]);if e==nil&&mid>0{sendSelectedMedia(ctx,b,store,uid,id,mid,admin)}}
 }
}
