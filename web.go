package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
)

const webAuthCookieName = "spy_web_token"

type WebServer struct {
	store         *MessageStore
	bot           *bot.Bot
	addr          string
	token         string
	primaryAdminID int64
	maxMediaBytes int64

	server *http.Server
}

type chatMessageView struct {
	MessageID       int
	Sender          string
	At              string
	Text            string
	Caption         string
	PreviousAt      string
	PreviousText    string
	PreviousCaption string
	HasPrevious     bool
	EditCount       int
	MediaType       string
	MediaURL        string
	IsOwner         bool
	IsDeleted       bool
	IsEdited        bool
	ReplyToID       int
	HasMedia        bool
	HasContent      bool
	StatusLabel     string
}

type indexPageData struct {
	Search   string
	Page     int
	HasPrev  bool
	HasNext  bool
	PrevPage int
	NextPage int
	Users    []BotUserSummary
}

type userChatsPageData struct {
	User          BotUserSummary
	UserPath      string
	Search        string
	Page          int
	HasPrev       bool
	HasNext       bool
	PrevPage      int
	NextPage      int
	Conversations []ConversationSummary
}

type chatPageData struct {
	Conversation ConversationSummary
	UserURL      string
	Messages     []chatMessageView
	Page         int
	HasPrev      bool
	HasNext      bool
	PrevPage     int
	NextPage     int
	Limit        int
}

func NewWebServer(store *MessageStore, botClient *bot.Bot, addr, token string, maxMediaBytes int64, primaryAdminID int64) *WebServer {
	if strings.TrimSpace(addr) == "" {
		addr = ":8090"
	}
	if maxMediaBytes <= 0 {
		maxMediaBytes = 50 << 20
	}

	ws := &WebServer{
		store:         store,
		bot:           botClient,
		addr:          addr,
		token:          strings.TrimSpace(token),
		primaryAdminID: primaryAdminID,
		maxMediaBytes:  maxMediaBytes,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", ws.withAuth(ws.handleIndex))
	mux.HandleFunc("/user/", ws.withAuth(ws.handleUserChats))
	mux.HandleFunc("/chat/", ws.withAuth(ws.handleChat))

	ws.server = &http.Server{
		Addr:              ws.addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	return ws
}

func (ws *WebServer) Start() error {
	return ws.server.ListenAndServe()
}

func (ws *WebServer) Shutdown(ctx context.Context) error {
	if ws.server == nil {
		return nil
	}
	return ws.server.Shutdown(ctx)
}

func (ws *WebServer) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		allowed, redirected := ws.authorize(w, r)
		if redirected {
			return
		}
		if !allowed {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<html><body style="font-family: sans-serif; padding: 24px;"><h2>Доступ закрыт</h2><p>Добавь <code>?token=...</code> к ссылке.</p></body></html>`))
			return
		}
		next(w, r)
	}
}

func signWebSession(secret string, userID, expiresAt int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(fmt.Sprintf("%d:%d", userID, expiresAt)))
	return hex.EncodeToString(mac.Sum(nil))
}

func validWebSession(secret string, primaryAdminID int64, rawUserID, rawExpiresAt, signature string, now time.Time) bool {
	userID, err := strconv.ParseInt(rawUserID, 10, 64)
	if err != nil || userID <= 0 || userID != primaryAdminID {
		return false
	}
	expiresAt, err := strconv.ParseInt(rawExpiresAt, 10, 64)
	if err != nil || expiresAt <= now.Unix() || expiresAt > now.Add(15*24*time.Hour).Unix() {
		return false
	}
	expected, err := hex.DecodeString(signWebSession(secret, userID, expiresAt))
	if err != nil {
		return false
	}
	provided, err := hex.DecodeString(signature)
	return err == nil && hmac.Equal(provided, expected)
}

func (ws *WebServer) authorize(w http.ResponseWriter, r *http.Request) (allowed bool, redirected bool) {
	if ws.token == "" || ws.primaryAdminID <= 0 {
		return false, false
	}

	query := r.URL.Query()
	uid, exp, sig := query.Get("uid"), query.Get("exp"), query.Get("sig")
	if uid != "" || exp != "" || sig != "" {
		if !validWebSession(ws.token, ws.primaryAdminID, uid, exp, sig, time.Now()) {
			return false, false
		}
		cookieValue := strings.Join([]string{uid, exp, sig}, "|")
		maxAge := int(time.Until(time.Unix(mustParseInt64(exp), 0)).Seconds())
		if maxAge < 1 {
			return false, false
		}
		http.SetCookie(w, &http.Cookie{
			Name:     webAuthCookieName,
			Value:    cookieValue,
			Path:     "/",
			HttpOnly: true,
			Secure:   r.TLS != nil,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   maxAge,
		})
		cleanURL := *r.URL
		q := cleanURL.Query()
		q.Del("uid")
		q.Del("exp")
		q.Del("sig")
		q.Del("token")
		cleanURL.RawQuery = q.Encode()
		http.Redirect(w, r, cleanURL.String(), http.StatusFound)
		return false, true
	}

	if cookie, err := r.Cookie(webAuthCookieName); err == nil {
		parts := strings.Split(cookie.Value, "|")
		if len(parts) == 3 && validWebSession(ws.token, ws.primaryAdminID, parts[0], parts[1], parts[2], time.Now()) {
			return true, false
		}
	}
	return false, false
}

func mustParseInt64(value string) int64 {
	parsed, _ := strconv.ParseInt(value, 10, 64)
	return parsed
}

func (ws *WebServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	search := strings.TrimSpace(r.URL.Query().Get("q"))
	page := parsePositiveInt(r.URL.Query().Get("page"), 1)
	limit := 30
	offset := (page - 1) * limit

	users, err := ws.store.ListBotUsersPaged(r.Context(), search, limit, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	data := indexPageData{
		Search:   search,
		Page:     page,
		HasPrev:  page > 1,
		HasNext:  len(users) == limit,
		PrevPage: maxInt(page-1, 1),
		NextPage: page + 1,
		Users:    users,
	}

	if err := indexTemplate.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (ws *WebServer) handleUserChats(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/user/"), "/")
	if path == "" {
		http.NotFound(w, r)
		return
	}
	if strings.Contains(path, "/") {
		http.NotFound(w, r)
		return
	}

	businessConnectionID, err := url.PathUnescape(path)
	if err != nil || strings.TrimSpace(businessConnectionID) == "" {
		http.NotFound(w, r)
		return
	}

	user, found, err := ws.store.BotUserByBusinessConnection(r.Context(), businessConnectionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}

	search := strings.TrimSpace(r.URL.Query().Get("q"))
	page := parsePositiveInt(r.URL.Query().Get("page"), 1)
	limit := 30
	offset := (page - 1) * limit

	conversations, err := ws.store.ListConversationsByBusinessConnectionPaged(
		r.Context(),
		businessConnectionID,
		search,
		limit,
		offset,
	)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	data := userChatsPageData{
		User:          user,
		UserPath:      url.PathEscape(businessConnectionID),
		Search:        search,
		Page:          page,
		HasPrev:       page > 1,
		HasNext:       len(conversations) == limit,
		PrevPage:      maxInt(page-1, 1),
		NextPage:      page + 1,
		Conversations: conversations,
	}

	if err := userChatsTemplate.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (ws *WebServer) handleChat(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/chat/"), "/")
	if path == "" {
		http.NotFound(w, r)
		return
	}

	parts := strings.Split(path, "/")
	conversationID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || conversationID <= 0 {
		http.NotFound(w, r)
		return
	}

	if len(parts) == 3 && parts[1] == "media" {
		ws.handleChatMedia(w, r, conversationID, parts[2])
		return
	}

	if len(parts) > 1 {
		http.NotFound(w, r)
		return
	}

	page := parsePositiveInt(r.URL.Query().Get("page"), 1)
	limit := parsePositiveInt(r.URL.Query().Get("limit"), 80)
	if limit > 200 {
		limit = 200
	}
	offset := (page - 1) * limit

	conversation, found, err := ws.store.ConversationByID(r.Context(), conversationID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}

	history, err := ws.store.HistoryByConversationPage(r.Context(), conversationID, limit, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	revisionsByMessage, err := ws.store.RevisionsByConversation(r.Context(), conversationID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	views := make([]chatMessageView, 0, len(history))
	for _, msg := range history {
		sender := storedSender(msg)
		statusLabel := ""
		if msg.IsDeleted {
			statusLabel = "Удалено"
		} else if msg.EditedAt != nil {
			statusLabel = "Редактировано"
		}

		view := chatMessageView{
			MessageID:   msg.MessageID,
			Sender:      sender,
			At:          msg.MessageDate.UTC().Format(time.RFC3339Nano),
			Text:        msg.Text,
			Caption:     msg.Caption,
			MediaType:   msg.MediaType,
			MediaURL:    fmt.Sprintf("/chat/%d/media/%d", conversationID, msg.MessageID),
			IsOwner:     msg.IsOwner,
			IsDeleted:   msg.IsDeleted,
			IsEdited:    msg.EditedAt != nil,
			ReplyToID:   msg.ReplyToMessageID,
			HasMedia:    msg.MediaType != "",
			HasContent:  msg.Text != "" || msg.Caption != "",
			StatusLabel: statusLabel,
		}

		if revisions := revisionsByMessage[msg.MessageID]; len(revisions) > 1 {
			prev := revisions[len(revisions)-2]
			view.HasPrevious = true
			view.PreviousAt = prev.OccurredAt.UTC().Format(time.RFC3339Nano)
			view.PreviousText = prev.Text
			view.PreviousCaption = prev.Caption
			view.EditCount = len(revisions) - 1
		}
		views = append(views, view)
	}

	data := chatPageData{
		Conversation: conversation,
		UserURL:      "/user/" + url.PathEscape(conversation.BusinessConnection),
		Messages:     views,
		Page:         page,
		HasPrev:      page > 1,
		HasNext:      offset+len(history) < conversation.MessageCount,
		PrevPage:     maxInt(page-1, 1),
		NextPage:     page + 1,
		Limit:        limit,
	}

	if err := chatTemplate.Execute(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (ws *WebServer) handleChatMedia(w http.ResponseWriter, r *http.Request, conversationID int64, rawMessageID string) {
	messageID, err := strconv.Atoi(rawMessageID)
	if err != nil || messageID <= 0 {
		http.NotFound(w, r)
		return
	}

	msg, found, err := ws.store.GetConversationMedia(r.Context(), conversationID, messageID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !found || msg.MediaType == "" {
		http.NotFound(w, r)
		return
	}

	if len(msg.MediaBytes) == 0 && msg.MediaFileID != "" && ws.bot != nil {
		downloaded, err := downloadTelegramFileWithRetry(r.Context(), ws.bot, msg.MediaFileID, ws.maxMediaBytes, 4, 250*time.Millisecond)
		if err == nil && len(downloaded.Data) > 0 {
			msg.MediaBytes = downloaded.Data
			if downloaded.Filename != "" {
				msg.MediaFilename = downloaded.Filename
			}
			if downloaded.MIME != "" {
				msg.MediaMIME = downloaded.MIME
			}

			if _, err := ws.store.UpdateConversationMediaPayload(
				r.Context(),
				conversationID,
				messageID,
				msg.MediaFilename,
				msg.MediaMIME,
				msg.MediaBytes,
			); err != nil {
				// Не роняем ответ клиенту из-за ошибки персиста.
			}
		}
	}

	if len(msg.MediaBytes) == 0 {
		http.NotFound(w, r)
		return
	}

	contentType := strings.TrimSpace(msg.MediaMIME)
	if contentType == "" || contentType == "application/octet-stream" {
		switch msg.MediaType {
		case "photo": contentType = "image/jpeg"
		case "video", "animation", "video_note": contentType = "video/mp4"
		case "voice": contentType = "audio/ogg"
		case "audio": contentType = "audio/mpeg"
		case "sticker": contentType = "image/webp"
		default:
			if contentType == "" { contentType = "application/octet-stream" }
		}
	}

	filename := msg.MediaFilename
	if filename == "" {
		filename = fmt.Sprintf("media_%d", msg.MessageID)
		if msg.MediaType == "photo" {
			filename += ".jpg"
		}
		if msg.MediaType == "video" {
			filename += ".mp4"
		}
	}
	filename = filepath.Base(filename)
	if filename == "." || filename == "/" {
		filename = "media.bin"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(
		w,
		r,
		filename,
		msg.UpdatedAt,
		bytes.NewReader(msg.MediaBytes),
	)
}

func parsePositiveInt(raw string, fallback int) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var indexTemplate = template.Must(template.New("index").Funcs(template.FuncMap{
	"formatTimePtr": func(t *time.Time) string {
		if t == nil {
			return "n/a"
		}
		return t.Local().Format("02 Jan 2006 15:04")
	},
	"urlQuery": url.QueryEscape,
	"urlPath":  url.PathEscape,
}).Parse(`
<!doctype html>
<html lang="ru">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>DialogSpy — Control Center</title>
  <style>
    :root {
      --bg: #f2efe8;
      --card: #fffaf1;
      --ink: #1f2a44;
      --muted: #6f7c94;
      --accent: #e4572e;
      --accent-2: #3d7ea6;
      --line: #d7d0bf;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: "Manrope", "IBM Plex Sans", "Segoe UI", sans-serif;
      color: var(--ink);
      background:
        radial-gradient(circle at 15% 10%, #fff7e2 0, #f2efe8 45%),
        linear-gradient(140deg, #f8f4ec 0%, #ebe4d6 100%);
      min-height: 100vh;
      padding: 20px;
    }
    .wrap { max-width: 1100px; margin: 0 auto; }
    .hero {
      background: linear-gradient(125deg, #1f2a44, #3d7ea6);
      color: #fff;
      border-radius: 22px;
      padding: 22px 24px;
      box-shadow: 0 14px 32px rgba(23, 35, 56, 0.22);
    }
    .hero h1 {
      margin: 0;
      font-family: "Space Grotesk", "Manrope", sans-serif;
      letter-spacing: 0.02em;
      font-size: 1.5rem;
    }
    .hero p { margin: 8px 0 0; opacity: 0.9; }
    .controls {
      margin: 16px 0 20px;
      display: grid;
      grid-template-columns: 1fr auto;
      gap: 10px;
    }
    input[type="text"] {
      width: 100%;
      border: 1px solid var(--line);
      border-radius: 12px;
      padding: 11px 13px;
      font-size: 15px;
      background: #fff;
    }
    button, .btn {
      border: none;
      background: var(--accent);
      color: #fff;
      border-radius: 12px;
      padding: 11px 16px;
      font-weight: 700;
      text-decoration: none;
      display: inline-block;
    }
    .grid {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(290px, 1fr));
      gap: 14px;
    }
    .card {
      background: var(--card);
      border: 1px solid var(--line);
      border-radius: 18px;
      padding: 14px;
      box-shadow: 0 8px 20px rgba(80, 66, 33, 0.08);
    }
    .title { margin: 0 0 6px; font-size: 1.05rem; }
    .meta { color: var(--muted); font-size: 0.9rem; margin: 0 0 10px; }
    .stats {
      display: flex; gap: 10px; flex-wrap: wrap;
      margin-bottom: 10px;
      font-size: 0.85rem;
    }
    .badge {
      background: #eff4ff;
      color: #2e4a79;
      border-radius: 999px;
      padding: 4px 10px;
      font-weight: 700;
    }
    .preview {
      color: #3d4658;
      font-size: 0.9rem;
      min-height: 2.8em;
      margin-bottom: 10px;
    }
    .pager {
      margin-top: 18px;
      display: flex;
      gap: 10px;
      align-items: center;
    }
    .pager .btn.alt { background: var(--accent-2); }
    .empty {
      margin-top: 16px;
      border: 1px dashed var(--line);
      border-radius: 14px;
      padding: 18px;
      color: var(--muted);
      background: #fff;
    }
    @media (max-width: 640px) {
      body { padding: 12px; }
      .controls { grid-template-columns: 1fr; }
    }
  
    /* DialogSpy visual system */
    :root {
      color-scheme: dark;
      --bg: #090d18;
      --card: rgba(19, 27, 45, .88);
      --ink: #edf2ff;
      --muted: #8d9ab6;
      --accent: #8b5cf6;
      --accent-2: #3978e8;
      --line: rgba(139, 158, 195, .17);
    }
    html { background: #090d18; }
    body {
      color: var(--ink) !important;
      background:
        radial-gradient(ellipse at 12% 0%, rgba(87, 67, 173, .22), transparent 38%),
        radial-gradient(ellipse at 90% 12%, rgba(37, 99, 235, .16), transparent 32%),
        #090d18 !important;
      font-family: Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif !important;
      letter-spacing: .005em;
    }
    .wrap { max-width: 1180px !important; }
    .hero {
      background: linear-gradient(120deg, rgba(27, 35, 62, .98), rgba(37, 48, 88, .94)) !important;
      border: 1px solid rgba(151, 132, 255, .22);
      border-radius: 24px !important;
      box-shadow: 0 24px 70px rgba(0,0,0,.32), inset 0 1px rgba(255,255,255,.05) !important;
      padding: 28px !important;
    }
    .hero h1, .dossier h1 { letter-spacing: -.035em !important; font-weight: 750; }
    .hero p { color: #b8c4df; }
    .controls { margin: 20px 0 22px !important; }
    input[type="text"] {
      background: rgba(17, 25, 43, .9) !important;
      color: var(--ink) !important;
      border: 1px solid var(--line) !important;
      border-radius: 14px !important;
      padding: 13px 15px !important;
      outline: none;
    }
    input[type="text"]:focus { border-color: rgba(139,92,246,.8) !important; box-shadow: 0 0 0 3px rgba(139,92,246,.13); }
    button, .btn {
      background: linear-gradient(135deg, #7654e8, #3978e8) !important;
      border: 1px solid rgba(190,180,255,.2) !important;
      border-radius: 13px !important;
      color: #fff !important;
      padding: 11px 16px !important;
      box-shadow: 0 8px 22px rgba(70, 76, 190, .2);
      transition: transform .18s ease, filter .18s ease, box-shadow .18s ease;
      cursor: pointer;
    }
    button:hover, .btn:hover { transform: translateY(-2px); filter: brightness(1.12); box-shadow: 0 12px 28px rgba(70,76,190,.28); }
    .btn.alt, .pager .btn.prev { background: rgba(40, 52, 78, .95) !important; }
    .grid { gap: 16px !important; }
    .card, .dossier {
      color: var(--ink) !important;
      background: linear-gradient(145deg, rgba(23,32,53,.96), rgba(15,22,39,.96)) !important;
      border: 1px solid var(--line) !important;
      border-radius: 20px !important;
      box-shadow: 0 14px 36px rgba(0,0,0,.22) !important;
      padding: 18px !important;
      transition: transform .18s ease, border-color .18s ease, box-shadow .18s ease;
    }
    .card:hover { transform: translateY(-3px); border-color: rgba(139,92,246,.42) !important; box-shadow: 0 20px 44px rgba(0,0,0,.3) !important; }
    .title { color: #f2f5ff; letter-spacing: -.02em; }
    .meta { color: #8f9db9 !important; }
    .preview { color: #c4cee3 !important; }
    .stats { gap: 8px !important; }
    .badge {
      background: rgba(111, 87, 220, .16) !important;
      color: #c8c0ff !important;
      border: 1px solid rgba(139,92,246,.2);
      border-radius: 999px;
      padding: 6px 10px !important;
      font-size: .82rem;
    }
    .empty {
      color: #aab6cf !important;
      background: rgba(18,26,44,.8) !important;
      border: 1px dashed rgba(139,158,195,.3) !important;
      border-radius: 18px !important;
    }
    .pager { margin: 22px 0 8px !important; }
    .msg {
      color: #e8edfb !important;
      background: linear-gradient(145deg, rgba(26,37,61,.96), rgba(18,27,46,.96)) !important;
      border: 1px solid rgba(137,154,192,.18) !important;
      border-radius: 18px !important;
      padding: 14px 16px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.18) !important;
    }
    .msg.owner {
      background: linear-gradient(145deg, rgba(48,42,91,.96), rgba(28,36,68,.96)) !important;
      border-color: rgba(139,92,246,.34) !important;
    }
    .head { color: #9eacc8 !important; }
    .body { color: #eef2ff; line-height: 1.55 !important; overflow-wrap: anywhere; }
    .cap { color: #c0cbe2 !important; }
    .reply { color: #a99be9 !important; }
    .status { color: #f2bf75 !important; }
    .previous {
      color: #c8d1e6 !important;
      background: rgba(11,17,30,.72) !important;
      border: 1px dashed rgba(139,158,195,.3) !important;
      border-radius: 12px !important;
    }
    .previous-head, .previous-cap { color: #a6b1cb !important; }
    img.media-photo, video.media-video {
      border: 1px solid rgba(139,158,195,.25) !important;
      border-radius: 14px !important;
      box-shadow: 0 10px 24px rgba(0,0,0,.22);
    }
    a { color: #b8aaff; }
    @media (max-width: 640px) {
      body { padding: 12px !important; }
      .hero { padding: 21px !important; border-radius: 19px !important; }
      .grid { grid-template-columns: 1fr !important; }
      .controls { grid-template-columns: 1fr !important; }
      .msg { max-width: 100% !important; }
    }


    /* DialogSpy Studio — unified responsive dashboard */
    :root {
      color-scheme: dark;
      --ds-bg: #080c17;
      --ds-panel: rgba(17, 25, 43, .92);
      --ds-panel-2: rgba(22, 32, 54, .92);
      --ds-line: rgba(151, 166, 205, .16);
      --ds-text: #f0f3ff;
      --ds-muted: #93a0bd;
      --ds-violet: #9a7bff;
      --ds-blue: #5794ff;
    }
    html { min-height: 100%; background: var(--ds-bg); }
    body {
      min-height: 100vh;
      color: var(--ds-text) !important;
      background:
        radial-gradient(ellipse at 8% -10%, rgba(119, 83, 255, .20), transparent 34%),
        radial-gradient(ellipse at 95% 8%, rgba(45, 117, 255, .15), transparent 30%),
        linear-gradient(160deg, #0a1020 0%, #080c17 58%, #0b1020 100%) !important;
      font-family: Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif !important;
      letter-spacing: .005em;
      padding: 28px clamp(14px, 3vw, 36px) !important;
    }
    .wrap { width: min(1180px, 100%); max-width: 1180px !important; margin: 0 auto; }
    .wrap::before {
      content: "DIALOGSPY  /  PRIVATE ARCHIVE";
      display: block;
      margin: 0 0 18px 2px;
      color: #a9b5d1;
      font-size: .72rem;
      font-weight: 800;
      letter-spacing: .19em;
    }
    .hero, .dossier {
      position: relative;
      overflow: hidden;
      color: var(--ds-text) !important;
      background:
        radial-gradient(circle at 90% 0%, rgba(117, 91, 255, .18), transparent 34%),
        linear-gradient(135deg, rgba(27, 38, 66, .98), rgba(15, 23, 41, .98)) !important;
      border: 1px solid rgba(151, 132, 255, .22) !important;
      border-radius: 26px !important;
      padding: clamp(22px, 3vw, 34px) !important;
      box-shadow: 0 24px 70px rgba(0,0,0,.28), inset 0 1px rgba(255,255,255,.045) !important;
    }
    .hero::after, .dossier::after {
      content: "";
      position: absolute;
      width: 190px; height: 190px;
      right: -85px; bottom: -125px;
      border: 1px solid rgba(167, 146, 255, .18);
      border-radius: 50%;
      box-shadow: 0 0 0 22px rgba(167,146,255,.025), 0 0 0 45px rgba(167,146,255,.02);
      pointer-events: none;
    }
    .hero h1, .dossier h1 {
      color: #f5f6ff !important;
      font-size: clamp(1.45rem, 3vw, 2rem) !important;
      font-weight: 780 !important;
      letter-spacing: -.045em !important;
      line-height: 1.18;
    }
    .hero p, .dossier .meta { color: #aab7d3 !important; line-height: 1.6; overflow-wrap: anywhere; }
    .topbar { margin: 0 0 16px !important; }
    .controls {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      gap: 12px;
      margin: 22px 0 !important;
      padding: 10px;
      background: rgba(17, 25, 43, .72);
      border: 1px solid var(--ds-line);
      border-radius: 18px;
      box-shadow: 0 12px 30px rgba(0,0,0,.14);
    }
    input[type="text"] {
      min-width: 0;
      color: var(--ds-text) !important;
      background: rgba(8, 13, 26, .8) !important;
      border: 1px solid transparent !important;
      border-radius: 12px !important;
      padding: 13px 15px !important;
      outline: none;
    }
    input[type="text"]::placeholder { color: #7583a2; }
    input[type="text"]:focus {
      border-color: rgba(154,123,255,.65) !important;
      box-shadow: 0 0 0 3px rgba(154,123,255,.12);
    }
    button, .btn {
      display: inline-flex !important;
      align-items: center;
      justify-content: center;
      gap: 8px;
      color: #fff !important;
      text-decoration: none !important;
      font-weight: 750 !important;
      background: linear-gradient(135deg, #8058ed, #397fe9) !important;
      border: 1px solid rgba(194,181,255,.22) !important;
      border-radius: 13px !important;
      padding: 11px 17px !important;
      box-shadow: 0 8px 22px rgba(74,76,190,.20);
      transition: transform .18s ease, filter .18s ease, box-shadow .18s ease;
      cursor: pointer;
    }
    button:hover, .btn:hover {
      transform: translateY(-2px);
      filter: brightness(1.1);
      box-shadow: 0 13px 28px rgba(74,76,190,.28);
    }
    .btn.alt, .pager .btn.prev {
      background: rgba(43, 55, 82, .92) !important;
      border-color: var(--ds-line) !important;
    }
    .grid {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(min(100%, 310px), 1fr));
      gap: 16px !important;
    }
    .card {
      min-width: 0;
      color: var(--ds-text) !important;
      background: linear-gradient(150deg, rgba(23,33,56,.96), rgba(14,21,38,.96)) !important;
      border: 1px solid var(--ds-line) !important;
      border-radius: 21px !important;
      padding: 20px !important;
      box-shadow: 0 14px 36px rgba(0,0,0,.19) !important;
      transition: transform .2s ease, border-color .2s ease, box-shadow .2s ease;
    }
    .card:hover {
      transform: translateY(-4px);
      border-color: rgba(154,123,255,.42) !important;
      box-shadow: 0 22px 46px rgba(0,0,0,.29) !important;
    }
    .title { color: #f1f3ff !important; font-size: 1.12rem !important; font-weight: 730; letter-spacing: -.025em; overflow-wrap: anywhere; }
    .meta { color: var(--ds-muted) !important; overflow-wrap: anywhere; line-height: 1.55; }
    .preview {
      min-height: 2.8em;
      color: #c4cee4 !important;
      line-height: 1.55;
      overflow-wrap: anywhere;
    }
    .stats { gap: 8px !important; margin: 13px 0 !important; }
    .badge {
      display: inline-flex;
      align-items: center;
      color: #d3caff !important;
      background: rgba(124, 95, 235, .13) !important;
      border: 1px solid rgba(154,123,255,.2) !important;
      border-radius: 999px !important;
      padding: 7px 11px !important;
      font-size: .8rem;
      font-weight: 720;
    }
    .empty {
      color: #aab7d0 !important;
      background: rgba(17,25,43,.76) !important;
      border: 1px dashed rgba(151,166,205,.27) !important;
      border-radius: 18px !important;
      padding: 24px !important;
    }
    .pager { display: flex; flex-wrap: wrap; gap: 10px; margin: 22px 0 8px !important; }
    .feed { gap: 13px !important; }
    .msg {
      max-width: min(88%, 820px);
      color: #e9edfb !important;
      background: linear-gradient(145deg, rgba(25,36,60,.98), rgba(16,25,44,.98)) !important;
      border: 1px solid rgba(143,160,198,.17) !important;
      border-radius: 19px !important;
      padding: 15px 17px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.17) !important;
    }
    .msg.owner {
      background: linear-gradient(145deg, rgba(49,43,91,.98), rgba(27,35,67,.98)) !important;
      border-color: rgba(154,123,255,.34) !important;
    }
    .head { color: #9eacc9 !important; flex-wrap: wrap; }
    .body { color: #f0f3ff !important; line-height: 1.62 !important; overflow-wrap: anywhere; }
    .cap { color: #c4cde2 !important; line-height: 1.5; }
    .reply { color: #b6a8ff !important; }
    .status { color: #ffc879 !important; }
    .previous {
      color: #cbd4e8 !important;
      background: rgba(8,13,26,.7) !important;
      border: 1px dashed rgba(151,166,205,.25) !important;
      border-radius: 13px !important;
      padding: 11px 13px !important;
    }
    .previous-head, .previous-cap { color: #aab7d0 !important; }
    img.media-photo, video.media-video {
      max-width: 100%;
      border: 1px solid rgba(151,166,205,.22) !important;
      border-radius: 15px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.22);
    }
    a { color: #b8aaff; }
    @media (max-width: 680px) {
      body { padding: 16px 12px !important; }
      .wrap::before { margin-bottom: 13px; font-size: .65rem; }
      .hero, .dossier { padding: 21px !important; border-radius: 20px !important; }
      .controls { grid-template-columns: 1fr; padding: 9px; }
      .controls button { width: 100%; }
      .grid { grid-template-columns: 1fr !important; }
      .card { padding: 17px !important; }
      .msg { max-width: 100%; padding: 13px !important; }
      .head { align-items: flex-start; }
    }
    @media (prefers-reduced-motion: reduce) {
      *, *::before, *::after { transition-duration: .01ms !important; animation-duration: .01ms !important; }
    }

    .voice-message {
      display: flex;
      align-items: center;
      gap: 12px;
      max-width: 420px;
      padding: 10px 12px;
      border-radius: 16px;
      background: rgba(112, 91, 220, .12);
      border: 1px solid rgba(139, 158, 195, .2);
    }
    .voice-icon { font-size: 1.35rem; flex: 0 0 auto; }
    .voice-player { min-width: 0; flex: 1; }
    .voice-player audio { display: block; width: 100%; min-width: 220px; max-width: 330px; height: 38px; }
    .voice-label { display: block; margin-top: 4px; color: var(--muted); font-size: .78rem; }
    .local-time { white-space: nowrap; }
  </style>
</head>
<body>
  <div class="wrap">
    <section class="hero">
      <h1>DialogSpy <span style="color:#a99bff">/</span> Control Center</h1>
      <p>Единый центр управления архивами и подключениями.</p>
    </section>

    <form class="controls" method="get" action="/">
      <input type="text" name="q" value="{{.Search}}" placeholder="Поиск по business connection, имени, username или user_id" />
      <button type="submit">Найти</button>
    </form>

    {{if .Users}}
      <section class="grid">
      {{range .Users}}
        <article class="card">
          <h2 class="title">
            {{if .OwnerName}}{{.OwnerName}}{{else}}Пользователь бота{{end}}
            {{if .OwnerUsername}} · @{{.OwnerUsername}}{{end}}
          </h2>
          <p class="meta">
            {{if .OwnerUserID}}user_id {{.OwnerUserID}} · {{end}}
            business {{.BusinessConnection}}
          </p>
          <div class="stats">
            <span class="badge">Личных чатов {{.ConversationsCount}}</span>
            <span class="badge">Сообщения {{.MessageCount}}</span>
            <span class="badge">Медиа {{.MediaCount}}</span>
          </div>
          <p class="preview">{{if .LastPreview}}{{.LastPreview}}{{else}}Нет данных{{end}}</p>
          <p class="meta">Обновлено: {{formatTimePtr .LastMessageAt}}</p>
          <a class="btn" href="/user/{{urlPath .BusinessConnection}}">Открыть чаты</a>
        </article>
      {{end}}
      </section>
    {{else}}
      <div class="empty">Пользователи не найдены.</div>
    {{end}}

    <div class="pager">
      {{if .HasPrev}}
        <a class="btn alt" href="/?q={{urlQuery .Search}}&page={{.PrevPage}}">Назад</a>
      {{end}}
      {{if .HasNext}}
        <a class="btn" href="/?q={{urlQuery .Search}}&page={{.NextPage}}">Вперёд</a>
      {{end}}
    </div>
  </div>
  <script>
    // Render UTC timestamps in each viewer's own browser timezone.
    document.querySelectorAll("time.local-time[datetime]").forEach((node) => {
      const date = new Date(node.dateTime);
      if (!Number.isNaN(date.getTime())) {
        node.textContent = new Intl.DateTimeFormat(undefined, {
          year: "numeric", month: "2-digit", day: "2-digit",
          hour: "2-digit", minute: "2-digit", hourCycle: "h23"
        }).format(date);
        node.title = Intl.DateTimeFormat().resolvedOptions().timeZone || "local time";
      }
    });
  </script>
</body>
</html>
`))

var userChatsTemplate = template.Must(template.New("user-chats").Funcs(template.FuncMap{
	"formatTimePtr": func(t *time.Time) string {
		if t == nil {
			return "n/a"
		}
		return t.Local().Format("02 Jan 2006 15:04")
	},
	"urlQuery": url.QueryEscape,
}).Parse(`
<!doctype html>
<html lang="ru">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>DialogSpy — Архивы пользователя</title>
  <style>
    :root {
      --bg: #f2efe8;
      --card: #fffaf1;
      --ink: #1f2a44;
      --muted: #6f7c94;
      --accent: #e4572e;
      --accent-2: #3d7ea6;
      --line: #d7d0bf;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: "Manrope", "IBM Plex Sans", "Segoe UI", sans-serif;
      color: var(--ink);
      background:
        radial-gradient(circle at 15% 10%, #fff7e2 0, #f2efe8 45%),
        linear-gradient(140deg, #f8f4ec 0%, #ebe4d6 100%);
      min-height: 100vh;
      padding: 20px;
    }
    .wrap { max-width: 1100px; margin: 0 auto; }
    .topbar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      margin-bottom: 14px;
    }
    .hero {
      background: linear-gradient(125deg, #1f2a44, #3d7ea6);
      color: #fff;
      border-radius: 22px;
      padding: 22px 24px;
      box-shadow: 0 14px 32px rgba(23, 35, 56, 0.22);
      margin-bottom: 14px;
    }
    .hero h1 {
      margin: 0;
      font-family: "Space Grotesk", "Manrope", sans-serif;
      letter-spacing: 0.02em;
      font-size: 1.45rem;
    }
    .hero p { margin: 8px 0 0; opacity: 0.92; }
    .btn {
      border: none;
      background: var(--accent);
      color: #fff;
      border-radius: 12px;
      padding: 10px 14px;
      font-weight: 700;
      text-decoration: none;
      display: inline-block;
    }
    .btn.alt { background: var(--accent-2); }
    .controls {
      margin: 16px 0 20px;
      display: grid;
      grid-template-columns: 1fr auto;
      gap: 10px;
    }
    input[type="text"] {
      width: 100%;
      border: 1px solid var(--line);
      border-radius: 12px;
      padding: 11px 13px;
      font-size: 15px;
      background: #fff;
    }
    .grid {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(290px, 1fr));
      gap: 14px;
    }
    .card {
      background: var(--card);
      border: 1px solid var(--line);
      border-radius: 18px;
      padding: 14px;
      box-shadow: 0 8px 20px rgba(80, 66, 33, 0.08);
    }
    .title { margin: 0 0 6px; font-size: 1.05rem; }
    .meta { color: var(--muted); font-size: 0.9rem; margin: 0 0 10px; }
    .stats {
      display: flex; gap: 10px; flex-wrap: wrap;
      margin-bottom: 10px;
      font-size: 0.85rem;
    }
    .badge {
      background: #eff4ff;
      color: #2e4a79;
      border-radius: 999px;
      padding: 4px 10px;
      font-weight: 700;
    }
    .preview {
      color: #3d4658;
      font-size: 0.9rem;
      min-height: 2.8em;
      margin-bottom: 10px;
    }
    .pager {
      margin-top: 18px;
      display: flex;
      gap: 10px;
      align-items: center;
    }
    .empty {
      margin-top: 16px;
      border: 1px dashed var(--line);
      border-radius: 14px;
      padding: 18px;
      color: var(--muted);
      background: #fff;
    }
    @media (max-width: 640px) {
      body { padding: 12px; }
      .controls { grid-template-columns: 1fr; }
      .topbar { flex-direction: column; align-items: flex-start; }
    }
  
    /* DialogSpy visual system */
    :root {
      color-scheme: dark;
      --bg: #090d18;
      --card: rgba(19, 27, 45, .88);
      --ink: #edf2ff;
      --muted: #8d9ab6;
      --accent: #8b5cf6;
      --accent-2: #3978e8;
      --line: rgba(139, 158, 195, .17);
    }
    html { background: #090d18; }
    body {
      color: var(--ink) !important;
      background:
        radial-gradient(ellipse at 12% 0%, rgba(87, 67, 173, .22), transparent 38%),
        radial-gradient(ellipse at 90% 12%, rgba(37, 99, 235, .16), transparent 32%),
        #090d18 !important;
      font-family: Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif !important;
      letter-spacing: .005em;
    }
    .wrap { max-width: 1180px !important; }
    .hero {
      background: linear-gradient(120deg, rgba(27, 35, 62, .98), rgba(37, 48, 88, .94)) !important;
      border: 1px solid rgba(151, 132, 255, .22);
      border-radius: 24px !important;
      box-shadow: 0 24px 70px rgba(0,0,0,.32), inset 0 1px rgba(255,255,255,.05) !important;
      padding: 28px !important;
    }
    .hero h1, .dossier h1 { letter-spacing: -.035em !important; font-weight: 750; }
    .hero p { color: #b8c4df; }
    .controls { margin: 20px 0 22px !important; }
    input[type="text"] {
      background: rgba(17, 25, 43, .9) !important;
      color: var(--ink) !important;
      border: 1px solid var(--line) !important;
      border-radius: 14px !important;
      padding: 13px 15px !important;
      outline: none;
    }
    input[type="text"]:focus { border-color: rgba(139,92,246,.8) !important; box-shadow: 0 0 0 3px rgba(139,92,246,.13); }
    button, .btn {
      background: linear-gradient(135deg, #7654e8, #3978e8) !important;
      border: 1px solid rgba(190,180,255,.2) !important;
      border-radius: 13px !important;
      color: #fff !important;
      padding: 11px 16px !important;
      box-shadow: 0 8px 22px rgba(70, 76, 190, .2);
      transition: transform .18s ease, filter .18s ease, box-shadow .18s ease;
      cursor: pointer;
    }
    button:hover, .btn:hover { transform: translateY(-2px); filter: brightness(1.12); box-shadow: 0 12px 28px rgba(70,76,190,.28); }
    .btn.alt, .pager .btn.prev { background: rgba(40, 52, 78, .95) !important; }
    .grid { gap: 16px !important; }
    .card, .dossier {
      color: var(--ink) !important;
      background: linear-gradient(145deg, rgba(23,32,53,.96), rgba(15,22,39,.96)) !important;
      border: 1px solid var(--line) !important;
      border-radius: 20px !important;
      box-shadow: 0 14px 36px rgba(0,0,0,.22) !important;
      padding: 18px !important;
      transition: transform .18s ease, border-color .18s ease, box-shadow .18s ease;
    }
    .card:hover { transform: translateY(-3px); border-color: rgba(139,92,246,.42) !important; box-shadow: 0 20px 44px rgba(0,0,0,.3) !important; }
    .title { color: #f2f5ff; letter-spacing: -.02em; }
    .meta { color: #8f9db9 !important; }
    .preview { color: #c4cee3 !important; }
    .stats { gap: 8px !important; }
    .badge {
      background: rgba(111, 87, 220, .16) !important;
      color: #c8c0ff !important;
      border: 1px solid rgba(139,92,246,.2);
      border-radius: 999px;
      padding: 6px 10px !important;
      font-size: .82rem;
    }
    .empty {
      color: #aab6cf !important;
      background: rgba(18,26,44,.8) !important;
      border: 1px dashed rgba(139,158,195,.3) !important;
      border-radius: 18px !important;
    }
    .pager { margin: 22px 0 8px !important; }
    .msg {
      color: #e8edfb !important;
      background: linear-gradient(145deg, rgba(26,37,61,.96), rgba(18,27,46,.96)) !important;
      border: 1px solid rgba(137,154,192,.18) !important;
      border-radius: 18px !important;
      padding: 14px 16px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.18) !important;
    }
    .msg.owner {
      background: linear-gradient(145deg, rgba(48,42,91,.96), rgba(28,36,68,.96)) !important;
      border-color: rgba(139,92,246,.34) !important;
    }
    .head { color: #9eacc8 !important; }
    .body { color: #eef2ff; line-height: 1.55 !important; overflow-wrap: anywhere; }
    .cap { color: #c0cbe2 !important; }
    .reply { color: #a99be9 !important; }
    .status { color: #f2bf75 !important; }
    .previous {
      color: #c8d1e6 !important;
      background: rgba(11,17,30,.72) !important;
      border: 1px dashed rgba(139,158,195,.3) !important;
      border-radius: 12px !important;
    }
    .previous-head, .previous-cap { color: #a6b1cb !important; }
    img.media-photo, video.media-video {
      border: 1px solid rgba(139,158,195,.25) !important;
      border-radius: 14px !important;
      box-shadow: 0 10px 24px rgba(0,0,0,.22);
    }
    a { color: #b8aaff; }
    @media (max-width: 640px) {
      body { padding: 12px !important; }
      .hero { padding: 21px !important; border-radius: 19px !important; }
      .grid { grid-template-columns: 1fr !important; }
      .controls { grid-template-columns: 1fr !important; }
      .msg { max-width: 100% !important; }
    }


    /* DialogSpy Studio — unified responsive dashboard */
    :root {
      color-scheme: dark;
      --ds-bg: #080c17;
      --ds-panel: rgba(17, 25, 43, .92);
      --ds-panel-2: rgba(22, 32, 54, .92);
      --ds-line: rgba(151, 166, 205, .16);
      --ds-text: #f0f3ff;
      --ds-muted: #93a0bd;
      --ds-violet: #9a7bff;
      --ds-blue: #5794ff;
    }
    html { min-height: 100%; background: var(--ds-bg); }
    body {
      min-height: 100vh;
      color: var(--ds-text) !important;
      background:
        radial-gradient(ellipse at 8% -10%, rgba(119, 83, 255, .20), transparent 34%),
        radial-gradient(ellipse at 95% 8%, rgba(45, 117, 255, .15), transparent 30%),
        linear-gradient(160deg, #0a1020 0%, #080c17 58%, #0b1020 100%) !important;
      font-family: Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif !important;
      letter-spacing: .005em;
      padding: 28px clamp(14px, 3vw, 36px) !important;
    }
    .wrap { width: min(1180px, 100%); max-width: 1180px !important; margin: 0 auto; }
    .wrap::before {
      content: "DIALOGSPY  /  PRIVATE ARCHIVE";
      display: block;
      margin: 0 0 18px 2px;
      color: #a9b5d1;
      font-size: .72rem;
      font-weight: 800;
      letter-spacing: .19em;
    }
    .hero, .dossier {
      position: relative;
      overflow: hidden;
      color: var(--ds-text) !important;
      background:
        radial-gradient(circle at 90% 0%, rgba(117, 91, 255, .18), transparent 34%),
        linear-gradient(135deg, rgba(27, 38, 66, .98), rgba(15, 23, 41, .98)) !important;
      border: 1px solid rgba(151, 132, 255, .22) !important;
      border-radius: 26px !important;
      padding: clamp(22px, 3vw, 34px) !important;
      box-shadow: 0 24px 70px rgba(0,0,0,.28), inset 0 1px rgba(255,255,255,.045) !important;
    }
    .hero::after, .dossier::after {
      content: "";
      position: absolute;
      width: 190px; height: 190px;
      right: -85px; bottom: -125px;
      border: 1px solid rgba(167, 146, 255, .18);
      border-radius: 50%;
      box-shadow: 0 0 0 22px rgba(167,146,255,.025), 0 0 0 45px rgba(167,146,255,.02);
      pointer-events: none;
    }
    .hero h1, .dossier h1 {
      color: #f5f6ff !important;
      font-size: clamp(1.45rem, 3vw, 2rem) !important;
      font-weight: 780 !important;
      letter-spacing: -.045em !important;
      line-height: 1.18;
    }
    .hero p, .dossier .meta { color: #aab7d3 !important; line-height: 1.6; overflow-wrap: anywhere; }
    .topbar { margin: 0 0 16px !important; }
    .controls {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      gap: 12px;
      margin: 22px 0 !important;
      padding: 10px;
      background: rgba(17, 25, 43, .72);
      border: 1px solid var(--ds-line);
      border-radius: 18px;
      box-shadow: 0 12px 30px rgba(0,0,0,.14);
    }
    input[type="text"] {
      min-width: 0;
      color: var(--ds-text) !important;
      background: rgba(8, 13, 26, .8) !important;
      border: 1px solid transparent !important;
      border-radius: 12px !important;
      padding: 13px 15px !important;
      outline: none;
    }
    input[type="text"]::placeholder { color: #7583a2; }
    input[type="text"]:focus {
      border-color: rgba(154,123,255,.65) !important;
      box-shadow: 0 0 0 3px rgba(154,123,255,.12);
    }
    button, .btn {
      display: inline-flex !important;
      align-items: center;
      justify-content: center;
      gap: 8px;
      color: #fff !important;
      text-decoration: none !important;
      font-weight: 750 !important;
      background: linear-gradient(135deg, #8058ed, #397fe9) !important;
      border: 1px solid rgba(194,181,255,.22) !important;
      border-radius: 13px !important;
      padding: 11px 17px !important;
      box-shadow: 0 8px 22px rgba(74,76,190,.20);
      transition: transform .18s ease, filter .18s ease, box-shadow .18s ease;
      cursor: pointer;
    }
    button:hover, .btn:hover {
      transform: translateY(-2px);
      filter: brightness(1.1);
      box-shadow: 0 13px 28px rgba(74,76,190,.28);
    }
    .btn.alt, .pager .btn.prev {
      background: rgba(43, 55, 82, .92) !important;
      border-color: var(--ds-line) !important;
    }
    .grid {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(min(100%, 310px), 1fr));
      gap: 16px !important;
    }
    .card {
      min-width: 0;
      color: var(--ds-text) !important;
      background: linear-gradient(150deg, rgba(23,33,56,.96), rgba(14,21,38,.96)) !important;
      border: 1px solid var(--ds-line) !important;
      border-radius: 21px !important;
      padding: 20px !important;
      box-shadow: 0 14px 36px rgba(0,0,0,.19) !important;
      transition: transform .2s ease, border-color .2s ease, box-shadow .2s ease;
    }
    .card:hover {
      transform: translateY(-4px);
      border-color: rgba(154,123,255,.42) !important;
      box-shadow: 0 22px 46px rgba(0,0,0,.29) !important;
    }
    .title { color: #f1f3ff !important; font-size: 1.12rem !important; font-weight: 730; letter-spacing: -.025em; overflow-wrap: anywhere; }
    .meta { color: var(--ds-muted) !important; overflow-wrap: anywhere; line-height: 1.55; }
    .preview {
      min-height: 2.8em;
      color: #c4cee4 !important;
      line-height: 1.55;
      overflow-wrap: anywhere;
    }
    .stats { gap: 8px !important; margin: 13px 0 !important; }
    .badge {
      display: inline-flex;
      align-items: center;
      color: #d3caff !important;
      background: rgba(124, 95, 235, .13) !important;
      border: 1px solid rgba(154,123,255,.2) !important;
      border-radius: 999px !important;
      padding: 7px 11px !important;
      font-size: .8rem;
      font-weight: 720;
    }
    .empty {
      color: #aab7d0 !important;
      background: rgba(17,25,43,.76) !important;
      border: 1px dashed rgba(151,166,205,.27) !important;
      border-radius: 18px !important;
      padding: 24px !important;
    }
    .pager { display: flex; flex-wrap: wrap; gap: 10px; margin: 22px 0 8px !important; }
    .feed { gap: 13px !important; }
    .msg {
      max-width: min(88%, 820px);
      color: #e9edfb !important;
      background: linear-gradient(145deg, rgba(25,36,60,.98), rgba(16,25,44,.98)) !important;
      border: 1px solid rgba(143,160,198,.17) !important;
      border-radius: 19px !important;
      padding: 15px 17px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.17) !important;
    }
    .msg.owner {
      background: linear-gradient(145deg, rgba(49,43,91,.98), rgba(27,35,67,.98)) !important;
      border-color: rgba(154,123,255,.34) !important;
    }
    .head { color: #9eacc9 !important; flex-wrap: wrap; }
    .body { color: #f0f3ff !important; line-height: 1.62 !important; overflow-wrap: anywhere; }
    .cap { color: #c4cde2 !important; line-height: 1.5; }
    .reply { color: #b6a8ff !important; }
    .status { color: #ffc879 !important; }
    .previous {
      color: #cbd4e8 !important;
      background: rgba(8,13,26,.7) !important;
      border: 1px dashed rgba(151,166,205,.25) !important;
      border-radius: 13px !important;
      padding: 11px 13px !important;
    }
    .previous-head, .previous-cap { color: #aab7d0 !important; }
    img.media-photo, video.media-video {
      max-width: 100%;
      border: 1px solid rgba(151,166,205,.22) !important;
      border-radius: 15px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.22);
    }
    a { color: #b8aaff; }
    @media (max-width: 680px) {
      body { padding: 16px 12px !important; }
      .wrap::before { margin-bottom: 13px; font-size: .65rem; }
      .hero, .dossier { padding: 21px !important; border-radius: 20px !important; }
      .controls { grid-template-columns: 1fr; padding: 9px; }
      .controls button { width: 100%; }
      .grid { grid-template-columns: 1fr !important; }
      .card { padding: 17px !important; }
      .msg { max-width: 100%; padding: 13px !important; }
      .head { align-items: flex-start; }
    }
    @media (prefers-reduced-motion: reduce) {
      *, *::before, *::after { transition-duration: .01ms !important; animation-duration: .01ms !important; }
    }

  </style>
</head>
<body>
  <div class="wrap">
    <div class="topbar">
      <a class="btn alt" href="/">← Все пользователи</a>
    </div>

    <section class="hero">
      <h1>
        {{if .User.OwnerName}}{{.User.OwnerName}}{{else}}Пользователь бота{{end}}
        {{if .User.OwnerUsername}} · @{{.User.OwnerUsername}}{{end}}
      </h1>
      <p>
        {{if .User.OwnerUserID}}user_id {{.User.OwnerUserID}} · {{end}}
        business {{.User.BusinessConnection}}
      </p>
      <p>Личных чатов: {{.User.ConversationsCount}} · Сообщений: {{.User.MessageCount}} · Медиа: {{.User.MediaCount}}</p>
    </section>

    <form class="controls" method="get" action="/user/{{.UserPath}}">
      <input type="text" name="q" value="{{.Search}}" placeholder="Поиск по имени чата, username или chat_id" />
      <button type="submit">Найти</button>
    </form>

    {{if .Conversations}}
      <section class="grid">
      {{range .Conversations}}
        <article class="card">
          <h2 class="title">{{.ChatTitle}}</h2>
          <p class="meta">#{{.ID}} · chat_id {{.ChatID}} {{if .ChatUsername}} · @{{.ChatUsername}}{{end}}</p>
          <div class="stats">
            <span class="badge">Сообщения {{.MessageCount}}</span>
            <span class="badge">Медиа {{.MediaCount}}</span>
          </div>
          <p class="preview">{{if .LastPreview}}{{.LastPreview}}{{else}}Нет данных{{end}}</p>
          <p class="meta">Обновлено: {{formatTimePtr .LastMessageAt}}</p>
          <a class="btn" href="/chat/{{.ID}}">Открыть досье</a>
        </article>
      {{end}}
      </section>
    {{else}}
      <div class="empty">Чаты не найдены.</div>
    {{end}}

    <div class="pager">
      {{if .HasPrev}}
        <a class="btn alt" href="/user/{{.UserPath}}?q={{urlQuery .Search}}&page={{.PrevPage}}">Назад</a>
      {{end}}
      {{if .HasNext}}
        <a class="btn" href="/user/{{.UserPath}}?q={{urlQuery .Search}}&page={{.NextPage}}">Вперёд</a>
      {{end}}
    </div>
  </div>
</body>
</html>
`))

var chatTemplate = template.Must(template.New("chat").Funcs(template.FuncMap{
	"urlQuery": url.QueryEscape,
}).Parse(`
<!doctype html>
<html lang="ru">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>{{.Conversation.ChatTitle}} - dossier</title>
  <style>
    :root {
      --bg: #f6f3ec;
      --ink: #1f2a44;
      --line: #d5ccba;
      --card: #fffdf8;
      --muted: #6f7c94;
      --owner: #e7f4ff;
      --peer: #fff1de;
      --accent: #e4572e;
      --accent2: #3d7ea6;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: "Manrope", "IBM Plex Sans", "Segoe UI", sans-serif;
      background: linear-gradient(160deg, #efe8da 0%, #f9f7f2 50%, #ece7dd 100%);
      color: var(--ink);
      min-height: 100vh;
      padding: 18px;
    }
    .wrap { max-width: 1100px; margin: 0 auto; }
    .topbar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      margin-bottom: 14px;
    }
    .btn {
      text-decoration: none;
      border-radius: 10px;
      padding: 8px 14px;
      color: #fff;
      background: var(--accent2);
      font-weight: 700;
      display: inline-block;
    }
    .dossier {
      background: var(--card);
      border: 1px solid var(--line);
      border-radius: 18px;
      padding: 16px;
      box-shadow: 0 10px 24px rgba(55, 43, 20, 0.08);
      margin-bottom: 16px;
    }
    .dossier h1 {
      margin: 0 0 6px;
      font-family: "Space Grotesk", "Manrope", sans-serif;
      font-size: 1.45rem;
    }
    .meta { color: var(--muted); font-size: 0.92rem; }
    .stats { display: flex; gap: 10px; flex-wrap: wrap; margin-top: 10px; }
    .badge {
      border-radius: 999px;
      background: #ecf6ff;
      color: #2e4a79;
      padding: 5px 11px;
      font-weight: 700;
      font-size: 0.88rem;
    }
    .feed {
      display: flex;
      flex-direction: column;
      gap: 11px;
    }
    .msg {
      max-width: 88%;
      border: 1px solid var(--line);
      border-radius: 14px;
      padding: 10px 12px;
      background: var(--peer);
      box-shadow: 0 6px 16px rgba(55, 40, 22, 0.06);
    }
    .msg.owner {
      margin-left: auto;
      background: var(--owner);
      border-color: #b8d9f2;
    }
    .head {
      display: flex;
      justify-content: space-between;
      align-items: center;
      gap: 12px;
      margin-bottom: 7px;
      font-size: 0.83rem;
      color: var(--muted);
    }
    .status {
      color: #9a6432;
      font-weight: 700;
    }
    .body { white-space: pre-wrap; line-height: 1.38; }
    .cap { margin-top: 6px; color: #4d576c; font-size: 0.95rem; white-space: pre-wrap; }
    .reply { margin-top: 5px; font-size: 0.83rem; color: #85653c; }
    .previous {
      margin-top: 8px;
      padding: 8px 10px;
      border-radius: 10px;
      border: 1px dashed #d5b896;
      background: #fff6ea;
      font-size: 0.9rem;
      color: #6b4c25;
    }
    .previous-head {
      font-size: 0.78rem;
      text-transform: uppercase;
      letter-spacing: 0.06em;
      margin-bottom: 5px;
      color: #89623a;
      font-weight: 700;
    }
    .previous-body { white-space: pre-wrap; }
    .previous-cap {
      margin-top: 5px;
      color: #79573a;
      font-size: 0.85rem;
      white-space: pre-wrap;
    }
    .media { margin-top: 8px; }
    img.media-photo {
      width: min(230px, 100%);
      max-height: 230px;
      object-fit: cover;
      border-radius: 12px;
      border: 1px solid #d6c8af;
      display: block;
    }
    video.media-video {
      width: min(300px, 100%);
      max-height: 240px;
      border-radius: 12px;
      border: 1px solid #d6c8af;
      display: block;
      background: #0f1726;
    }
    .pager {
      margin-top: 14px;
      display: flex;
      gap: 10px;
      align-items: center;
    }
    .pager .btn.prev { background: #8e9eb6; }
    .pager .btn.next { background: var(--accent); }
    .empty {
      padding: 18px;
      border: 1px dashed var(--line);
      border-radius: 14px;
      color: var(--muted);
      background: #fff;
    }
    @media (max-width: 780px) {
      .msg { max-width: 100%; }
      body { padding: 12px; }
    }
  
    /* DialogSpy visual system */
    :root {
      color-scheme: dark;
      --bg: #090d18;
      --card: rgba(19, 27, 45, .88);
      --ink: #edf2ff;
      --muted: #8d9ab6;
      --accent: #8b5cf6;
      --accent-2: #3978e8;
      --line: rgba(139, 158, 195, .17);
    }
    html { background: #090d18; }
    body {
      color: var(--ink) !important;
      background:
        radial-gradient(ellipse at 12% 0%, rgba(87, 67, 173, .22), transparent 38%),
        radial-gradient(ellipse at 90% 12%, rgba(37, 99, 235, .16), transparent 32%),
        #090d18 !important;
      font-family: Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif !important;
      letter-spacing: .005em;
    }
    .wrap { max-width: 1180px !important; }
    .hero {
      background: linear-gradient(120deg, rgba(27, 35, 62, .98), rgba(37, 48, 88, .94)) !important;
      border: 1px solid rgba(151, 132, 255, .22);
      border-radius: 24px !important;
      box-shadow: 0 24px 70px rgba(0,0,0,.32), inset 0 1px rgba(255,255,255,.05) !important;
      padding: 28px !important;
    }
    .hero h1, .dossier h1 { letter-spacing: -.035em !important; font-weight: 750; }
    .hero p { color: #b8c4df; }
    .controls { margin: 20px 0 22px !important; }
    input[type="text"] {
      background: rgba(17, 25, 43, .9) !important;
      color: var(--ink) !important;
      border: 1px solid var(--line) !important;
      border-radius: 14px !important;
      padding: 13px 15px !important;
      outline: none;
    }
    input[type="text"]:focus { border-color: rgba(139,92,246,.8) !important; box-shadow: 0 0 0 3px rgba(139,92,246,.13); }
    button, .btn {
      background: linear-gradient(135deg, #7654e8, #3978e8) !important;
      border: 1px solid rgba(190,180,255,.2) !important;
      border-radius: 13px !important;
      color: #fff !important;
      padding: 11px 16px !important;
      box-shadow: 0 8px 22px rgba(70, 76, 190, .2);
      transition: transform .18s ease, filter .18s ease, box-shadow .18s ease;
      cursor: pointer;
    }
    button:hover, .btn:hover { transform: translateY(-2px); filter: brightness(1.12); box-shadow: 0 12px 28px rgba(70,76,190,.28); }
    .btn.alt, .pager .btn.prev { background: rgba(40, 52, 78, .95) !important; }
    .grid { gap: 16px !important; }
    .card, .dossier {
      color: var(--ink) !important;
      background: linear-gradient(145deg, rgba(23,32,53,.96), rgba(15,22,39,.96)) !important;
      border: 1px solid var(--line) !important;
      border-radius: 20px !important;
      box-shadow: 0 14px 36px rgba(0,0,0,.22) !important;
      padding: 18px !important;
      transition: transform .18s ease, border-color .18s ease, box-shadow .18s ease;
    }
    .card:hover { transform: translateY(-3px); border-color: rgba(139,92,246,.42) !important; box-shadow: 0 20px 44px rgba(0,0,0,.3) !important; }
    .title { color: #f2f5ff; letter-spacing: -.02em; }
    .meta { color: #8f9db9 !important; }
    .preview { color: #c4cee3 !important; }
    .stats { gap: 8px !important; }
    .badge {
      background: rgba(111, 87, 220, .16) !important;
      color: #c8c0ff !important;
      border: 1px solid rgba(139,92,246,.2);
      border-radius: 999px;
      padding: 6px 10px !important;
      font-size: .82rem;
    }
    .empty {
      color: #aab6cf !important;
      background: rgba(18,26,44,.8) !important;
      border: 1px dashed rgba(139,158,195,.3) !important;
      border-radius: 18px !important;
    }
    .pager { margin: 22px 0 8px !important; }
    .msg {
      color: #e8edfb !important;
      background: linear-gradient(145deg, rgba(26,37,61,.96), rgba(18,27,46,.96)) !important;
      border: 1px solid rgba(137,154,192,.18) !important;
      border-radius: 18px !important;
      padding: 14px 16px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.18) !important;
    }
    .msg.owner {
      background: linear-gradient(145deg, rgba(48,42,91,.96), rgba(28,36,68,.96)) !important;
      border-color: rgba(139,92,246,.34) !important;
    }
    .head { color: #9eacc8 !important; }
    .body { color: #eef2ff; line-height: 1.55 !important; overflow-wrap: anywhere; }
    .cap { color: #c0cbe2 !important; }
    .reply { color: #a99be9 !important; }
    .status { color: #f2bf75 !important; }
    .previous {
      color: #c8d1e6 !important;
      background: rgba(11,17,30,.72) !important;
      border: 1px dashed rgba(139,158,195,.3) !important;
      border-radius: 12px !important;
    }
    .previous-head, .previous-cap { color: #a6b1cb !important; }
    img.media-photo, video.media-video {
      border: 1px solid rgba(139,158,195,.25) !important;
      border-radius: 14px !important;
      box-shadow: 0 10px 24px rgba(0,0,0,.22);
    }
    a { color: #b8aaff; }
    @media (max-width: 640px) {
      body { padding: 12px !important; }
      .hero { padding: 21px !important; border-radius: 19px !important; }
      .grid { grid-template-columns: 1fr !important; }
      .controls { grid-template-columns: 1fr !important; }
      .msg { max-width: 100% !important; }
    }


    /* DialogSpy Studio — unified responsive dashboard */
    :root {
      color-scheme: dark;
      --ds-bg: #080c17;
      --ds-panel: rgba(17, 25, 43, .92);
      --ds-panel-2: rgba(22, 32, 54, .92);
      --ds-line: rgba(151, 166, 205, .16);
      --ds-text: #f0f3ff;
      --ds-muted: #93a0bd;
      --ds-violet: #9a7bff;
      --ds-blue: #5794ff;
    }
    html { min-height: 100%; background: var(--ds-bg); }
    body {
      min-height: 100vh;
      color: var(--ds-text) !important;
      background:
        radial-gradient(ellipse at 8% -10%, rgba(119, 83, 255, .20), transparent 34%),
        radial-gradient(ellipse at 95% 8%, rgba(45, 117, 255, .15), transparent 30%),
        linear-gradient(160deg, #0a1020 0%, #080c17 58%, #0b1020 100%) !important;
      font-family: Inter, ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif !important;
      letter-spacing: .005em;
      padding: 28px clamp(14px, 3vw, 36px) !important;
    }
    .wrap { width: min(1180px, 100%); max-width: 1180px !important; margin: 0 auto; }
    .wrap::before {
      content: "DIALOGSPY  /  PRIVATE ARCHIVE";
      display: block;
      margin: 0 0 18px 2px;
      color: #a9b5d1;
      font-size: .72rem;
      font-weight: 800;
      letter-spacing: .19em;
    }
    .hero, .dossier {
      position: relative;
      overflow: hidden;
      color: var(--ds-text) !important;
      background:
        radial-gradient(circle at 90% 0%, rgba(117, 91, 255, .18), transparent 34%),
        linear-gradient(135deg, rgba(27, 38, 66, .98), rgba(15, 23, 41, .98)) !important;
      border: 1px solid rgba(151, 132, 255, .22) !important;
      border-radius: 26px !important;
      padding: clamp(22px, 3vw, 34px) !important;
      box-shadow: 0 24px 70px rgba(0,0,0,.28), inset 0 1px rgba(255,255,255,.045) !important;
    }
    .hero::after, .dossier::after {
      content: "";
      position: absolute;
      width: 190px; height: 190px;
      right: -85px; bottom: -125px;
      border: 1px solid rgba(167, 146, 255, .18);
      border-radius: 50%;
      box-shadow: 0 0 0 22px rgba(167,146,255,.025), 0 0 0 45px rgba(167,146,255,.02);
      pointer-events: none;
    }
    .hero h1, .dossier h1 {
      color: #f5f6ff !important;
      font-size: clamp(1.45rem, 3vw, 2rem) !important;
      font-weight: 780 !important;
      letter-spacing: -.045em !important;
      line-height: 1.18;
    }
    .hero p, .dossier .meta { color: #aab7d3 !important; line-height: 1.6; overflow-wrap: anywhere; }
    .topbar { margin: 0 0 16px !important; }
    .controls {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      gap: 12px;
      margin: 22px 0 !important;
      padding: 10px;
      background: rgba(17, 25, 43, .72);
      border: 1px solid var(--ds-line);
      border-radius: 18px;
      box-shadow: 0 12px 30px rgba(0,0,0,.14);
    }
    input[type="text"] {
      min-width: 0;
      color: var(--ds-text) !important;
      background: rgba(8, 13, 26, .8) !important;
      border: 1px solid transparent !important;
      border-radius: 12px !important;
      padding: 13px 15px !important;
      outline: none;
    }
    input[type="text"]::placeholder { color: #7583a2; }
    input[type="text"]:focus {
      border-color: rgba(154,123,255,.65) !important;
      box-shadow: 0 0 0 3px rgba(154,123,255,.12);
    }
    button, .btn {
      display: inline-flex !important;
      align-items: center;
      justify-content: center;
      gap: 8px;
      color: #fff !important;
      text-decoration: none !important;
      font-weight: 750 !important;
      background: linear-gradient(135deg, #8058ed, #397fe9) !important;
      border: 1px solid rgba(194,181,255,.22) !important;
      border-radius: 13px !important;
      padding: 11px 17px !important;
      box-shadow: 0 8px 22px rgba(74,76,190,.20);
      transition: transform .18s ease, filter .18s ease, box-shadow .18s ease;
      cursor: pointer;
    }
    button:hover, .btn:hover {
      transform: translateY(-2px);
      filter: brightness(1.1);
      box-shadow: 0 13px 28px rgba(74,76,190,.28);
    }
    .btn.alt, .pager .btn.prev {
      background: rgba(43, 55, 82, .92) !important;
      border-color: var(--ds-line) !important;
    }
    .grid {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(min(100%, 310px), 1fr));
      gap: 16px !important;
    }
    .card {
      min-width: 0;
      color: var(--ds-text) !important;
      background: linear-gradient(150deg, rgba(23,33,56,.96), rgba(14,21,38,.96)) !important;
      border: 1px solid var(--ds-line) !important;
      border-radius: 21px !important;
      padding: 20px !important;
      box-shadow: 0 14px 36px rgba(0,0,0,.19) !important;
      transition: transform .2s ease, border-color .2s ease, box-shadow .2s ease;
    }
    .card:hover {
      transform: translateY(-4px);
      border-color: rgba(154,123,255,.42) !important;
      box-shadow: 0 22px 46px rgba(0,0,0,.29) !important;
    }
    .title { color: #f1f3ff !important; font-size: 1.12rem !important; font-weight: 730; letter-spacing: -.025em; overflow-wrap: anywhere; }
    .meta { color: var(--ds-muted) !important; overflow-wrap: anywhere; line-height: 1.55; }
    .preview {
      min-height: 2.8em;
      color: #c4cee4 !important;
      line-height: 1.55;
      overflow-wrap: anywhere;
    }
    .stats { gap: 8px !important; margin: 13px 0 !important; }
    .badge {
      display: inline-flex;
      align-items: center;
      color: #d3caff !important;
      background: rgba(124, 95, 235, .13) !important;
      border: 1px solid rgba(154,123,255,.2) !important;
      border-radius: 999px !important;
      padding: 7px 11px !important;
      font-size: .8rem;
      font-weight: 720;
    }
    .empty {
      color: #aab7d0 !important;
      background: rgba(17,25,43,.76) !important;
      border: 1px dashed rgba(151,166,205,.27) !important;
      border-radius: 18px !important;
      padding: 24px !important;
    }
    .pager { display: flex; flex-wrap: wrap; gap: 10px; margin: 22px 0 8px !important; }
    .feed { gap: 13px !important; }
    .msg {
      max-width: min(88%, 820px);
      color: #e9edfb !important;
      background: linear-gradient(145deg, rgba(25,36,60,.98), rgba(16,25,44,.98)) !important;
      border: 1px solid rgba(143,160,198,.17) !important;
      border-radius: 19px !important;
      padding: 15px 17px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.17) !important;
    }
    .msg.owner {
      background: linear-gradient(145deg, rgba(49,43,91,.98), rgba(27,35,67,.98)) !important;
      border-color: rgba(154,123,255,.34) !important;
    }
    .head { color: #9eacc9 !important; flex-wrap: wrap; }
    .body { color: #f0f3ff !important; line-height: 1.62 !important; overflow-wrap: anywhere; }
    .cap { color: #c4cde2 !important; line-height: 1.5; }
    .reply { color: #b6a8ff !important; }
    .status { color: #ffc879 !important; }
    .previous {
      color: #cbd4e8 !important;
      background: rgba(8,13,26,.7) !important;
      border: 1px dashed rgba(151,166,205,.25) !important;
      border-radius: 13px !important;
      padding: 11px 13px !important;
    }
    .previous-head, .previous-cap { color: #aab7d0 !important; }
    img.media-photo, video.media-video {
      max-width: 100%;
      border: 1px solid rgba(151,166,205,.22) !important;
      border-radius: 15px !important;
      box-shadow: 0 12px 28px rgba(0,0,0,.22);
    }
    a { color: #b8aaff; }
    @media (max-width: 680px) {
      body { padding: 16px 12px !important; }
      .wrap::before { margin-bottom: 13px; font-size: .65rem; }
      .hero, .dossier { padding: 21px !important; border-radius: 20px !important; }
      .controls { grid-template-columns: 1fr; padding: 9px; }
      .controls button { width: 100%; }
      .grid { grid-template-columns: 1fr !important; }
      .card { padding: 17px !important; }
      .msg { max-width: 100%; padding: 13px !important; }
      .head { align-items: flex-start; }
    }
    @media (prefers-reduced-motion: reduce) {
      *, *::before, *::after { transition-duration: .01ms !important; animation-duration: .01ms !important; }
    }

  </style>
</head>
<body>
  <div class="wrap">
    <div class="topbar">
      <a class="btn" href="{{.UserURL}}">← Назад к чатам</a>
      <div class="meta">Досье #{{.Conversation.ID}}</div>
    </div>

    <section class="dossier">
      <h1>{{.Conversation.ChatTitle}}</h1>
      <div class="meta">
        chat_id {{.Conversation.ChatID}}
        {{if .Conversation.ChatUsername}} · @{{.Conversation.ChatUsername}}{{end}}
        · business {{.Conversation.BusinessConnection}}
      </div>
      <div class="stats">
        <span class="badge">Сообщения {{.Conversation.MessageCount}}</span>
        <span class="badge">Медиа {{.Conversation.MediaCount}}</span>
        <span class="badge">Страница {{.Page}}</span>
      </div>
    </section>

    {{if .Messages}}
    <section class="feed">
      {{range .Messages}}
      <article class="msg {{if .IsOwner}}owner{{end}}">
        <div class="head">
          <span>{{.Sender}} · #{{.MessageID}}</span>
          <span><time class="local-time" datetime="{{.At}}">{{.At}}</time> {{if .StatusLabel}} · <span class="status">{{.StatusLabel}}</span>{{end}}</span>
        </div>
        {{if .Text}}<div class="body">{{.Text}}</div>{{end}}
        {{if .Caption}}<div class="cap">📌 {{.Caption}}</div>{{end}}
        {{if .ReplyToID}}<div class="reply">↪ reply to #{{.ReplyToID}}</div>{{end}}
        {{if .HasPrevious}}
        <div class="previous">
          <div class="previous-head">Предыдущая версия · <time class="local-time" datetime="{{.PreviousAt}}">{{.PreviousAt}}</time> · правок: {{.EditCount}}</div>
          {{if .PreviousText}}<div class="previous-body">{{.PreviousText}}</div>{{end}}
          {{if .PreviousCaption}}<div class="previous-cap">📌 {{.PreviousCaption}}</div>{{end}}
        </div>
        {{end}}
        {{if .HasMedia}}
        <div class="media">
          {{if eq .MediaType "photo"}}
            <img class="media-photo" src="{{.MediaURL}}" loading="lazy" alt="Фотография" />
          {{else if or (eq .MediaType "video") (eq .MediaType "animation") (eq .MediaType "video_note")}}
            <video class="media-video" controls preload="metadata" src="{{.MediaURL}}"></video>
          {{else if or (eq .MediaType "voice") (eq .MediaType "audio")}}
            <div class="voice-message">
              <span class="voice-icon" aria-hidden="true">{{if eq .MediaType "voice"}}🎙{{else}}🎵{{end}}</span>
              <div class="voice-player">
                <audio controls preload="metadata" src="{{.MediaURL}}">Ваш браузер не поддерживает воспроизведение аудио.</audio>
                <span class="voice-label">{{if eq .MediaType "voice"}}Голосовое сообщение{{else}}Аудиофайл{{end}}</span>
              </div>
            </div>
          {{else if eq .MediaType "sticker"}}
            <a href="{{.MediaURL}}" target="_blank" rel="noopener">Открыть стикер</a>
          {{else}}
            <a href="{{.MediaURL}}">Открыть / скачать файл</a>
          {{end}}
        </div>
        {{end}}
      </article>
      {{end}}
    </section>
    {{else}}
    <div class="empty">Сообщения отсутствуют.</div>
    {{end}}

    <div class="pager">
      {{if .HasPrev}}
        <a class="btn prev" href="/chat/{{.Conversation.ID}}?page={{.PrevPage}}&limit={{.Limit}}">← Назад</a>
      {{end}}
      {{if .HasNext}}
        <a class="btn next" href="/chat/{{.Conversation.ID}}?page={{.NextPage}}&limit={{.Limit}}">Вперёд →</a>
      {{end}}
    </div>
  </div>
</body>
</html>
`))
