package main

import (
	"context"
	"strings"
	"sync"
)

var languageMu sync.RWMutex
var userLanguages = map[int64]string{}

func userLanguage(userID int64) string {
	languageMu.RLock()
	defer languageMu.RUnlock()
	if userLanguages[userID] == "en" { return "en" }
	return "ru"
}

func setCachedUserLanguage(userID int64, language string) {
	languageMu.Lock()
	defer languageMu.Unlock()
	if language == "en" { userLanguages[userID] = "en" } else { userLanguages[userID] = "ru" }
}

func translateBotText(userID int64, value string) string {
	if userLanguage(userID) != "en" { return value }
	replacements := [][2]string{
		{"Выберите язык меню команд:", "Choose the command menu language:"},
		{"🇷🇺 Русский", "🇷🇺 Russian"}, {"🇬🇧 English", "🇬🇧 English"},
		{"Язык меню команд установлен: русский.", "Command menu language set to Russian."},
		{"Не удалось изменить язык меню команд.", "Couldn't change the command menu language."},
		{"ℹ️ Что умеет бот?", "ℹ️ What can the bot do?"},
		{"Выберите раздел DialogSpy…", "Choose a DialogKeeper section…"},
		{"Не удалось загрузить собеседников.", "Couldn't load conversations."},
		{"🔎 Новый поиск", "🔎 New search"}, {"↩️ Все собеседники", "↩️ All conversations"},
		{"⬅️ Назад", "⬅️ Back"}, {"➡️ Далее", "➡️ Next"},
		{"🔎 Поиск по username / имени", "🔎 Search by username / name"},
		{"↩️ Сбросить поиск", "↩️ Clear search"},
		{"Отправь username (можно без @) или часть имени. Для отмены отправь /cancel.", "Send a username (with or without @) or part of a name. Send /cancel to stop."},
		{"Поиск отменён.", "Search cancelled."},
		{"Выберите раздел:", "Choose a section:"},
		{"💬 История", "💬 History"}, {"🗑 Удалённые", "🗑 Deleted"},
		{"🖼 Фото", "🖼 Photos"}, {"🎬 Видео", "🎬 Videos"},
		{"🎙 Голосовые", "🎙 Voice messages"}, {"📄 Файлы", "📄 Files"},
		{"🎵 Другое медиа", "🎵 Other media"},
		{"Диалог не найден.", "Conversation not found."},
		{"В этой категории пока нет сохранённых медиа.", "There is no saved media in this category yet."},
		{"Не удалось открыть выбранное медиа.", "Couldn't open the selected media."},
		{"Этот файл больше недоступен в архиве.", "This file is no longer available in the archive."},
		{"Показать →", "Show →"},
		{"📷 Сохранено новое фото", "📷 New photo saved"},
		{"Чат:", "Chat:"},
		{"🎬 Сохранено новое видео", "🎬 New video saved"},
		{"Не удалось открыть карточку собеседника.", "Couldn't open the conversation card."},
		{"Не удалось загрузить медиа:", "Couldn't load media:"},
		{"Показаны ", "Showing "}, {" из ", " of "}, {" собеседников", " conversations"},
		{"🗓️ Неделя", "🗓️ This week"}, {"📂 Все", "📂 All"},
		{"🗓️ Активные на этой неделе", "🗓️ Active this week"}, {"📂 Более ранние чаты", "📂 Older conversations"},
		{"Страница ", "Page "}, {"Выбери собеседника в разделе «Мои диалоги».", "Choose a conversation from the conversations section."},
		{"Не удалось определить собеседника.", "Couldn't identify the conversation."},
		{"Не удалось открыть события диалога.", "Couldn't open conversation events."},
		{"Не удалось загрузить события.", "Couldn't load events."},
		{"Событие не найдено или у вас нет доступа.", "Event not found or you don't have access."},
		{"Диалогов в архиве пока нет.", "There are no archived conversations yet."},
		{"АРХИВ ДИАЛОГОВ", "CONVERSATION ARCHIVE"}, {"Найдено диалогов:", "Conversations found:"},
		{"Сообщений:", "Messages:"}, {"Медиа:", "Media:"}, {"Последняя активность:", "Last activity:"},
		{"Использование:", "Usage:"}, {"Неизвестная команда.", "Unknown command."},
		{"Ошибка чтения статистики:", "Failed to read statistics:"},
		{"Ошибка чтения диалогов:", "Failed to read conversations:"},
		{"Ошибка чтения диалога:", "Failed to read conversation:"},
		{"Ошибка чтения медиа:", "Failed to read media:"},
		{"В этом диалоге нет медиа", "There is no media in this conversation"},
		{"Не удалось сохранить медиа:", "Couldn't save media:"},
		{"Не удалось отправить медиа:", "Couldn't send media:"},
		{"Не удалось открыть сохранённое медиа:", "Couldn't open saved media:"},
		{"Показано ", "Showing "}, {" событий", " events"},
		{"Удалённое сообщение", "Deleted message"}, {"Изменённое сообщение", "Edited message"},
		{"Сообщение удалено", "Message deleted"}, {"Сообщение изменено", "Message edited"},
		{"Старый текст", "Previous text"}, {"Новый текст", "New text"},
		{"Диалог", "Conversation"}, {"Выберите собеседника", "Choose a conversation"},
		{"Добро пожаловать в DialogKeeper!", "Welcome to DialogKeeper!"},
		{"Сохраняйте историю бизнес-диалогов и медиа, а также узнавайте об изменениях и удалениях сообщений.", "Keep a history of your business chats and media, and get notified when messages are edited or deleted."},
		{"Подключите Telegram Business — и бот будет отслеживать события, даже когда вы оффлайн.", "Connect Telegram Business and the bot will track events even while you're offline."},
		{"Ниже — две короткие демонстрации:", "Below are two short demos:"},
		{"Изменение сообщения", "Message edited"}, {"Удаление сообщения", "Message deleted"},
		{"Команды и возможности доступны в /help.", "Commands and features are available in /help."},
		{"Администраторский доступ активен.", "Administrator access is active."},
		{"Открой /help, чтобы посмотреть команды управления архивом.", "Open /help to view archive management commands."},
		{"Что умеет DialogKeeper?", "What can DialogKeeper do?"},
		{"DialogKeeper помогает сохранять важные события в ваших Telegram Business-диалогах.", "DialogKeeper helps preserve important events in your Telegram Business chats."},
		{"Изменение сообщений", "Message edits"}, {"бот фиксирует отредактированное сообщение и сохраняет предыдущую и новую версии, чтобы можно было посмотреть, что именно изменилось.", "the bot records edited messages and saves both the previous and new versions so you can see exactly what changed."},
		{"Удаление сообщений", "Message deletions"}, {"бот сохраняет содержимое удалённого сообщения и присылает отдельное уведомление. По кнопке «Показать» можно открыть сохранённые данные.", "the bot saves deleted message contents and sends a separate notification. Tap “Show” to view the saved data."},
		{"Архив", "Archive"}, {"позволяет просматривать историю событий, удалённые сообщения и сохранённые вложения по собеседникам.", "lets you browse event history, deleted messages, and saved attachments by conversation."},
		{"Бот продолжает работать, даже когда вы оффлайн.", "The bot keeps working even when you're offline."},
		{"Демонстрационные видео изменения и удаления сообщений будут добавлены отдельно.", "Demo videos for message edits and deletions will be added separately."},
		{"Доступ пока не открыт", "Access is not enabled yet"},
		{"Этот Telegram ID ещё не добавлен в список разрешённых пользователей. Обратись к администратору DialogSpy.", "This Telegram ID has not been added to the allowed users list yet. Contact the DialogKeeper administrator."},
		{"ВАШ АРХИВ · КОМАНДЫ", "YOUR ARCHIVE · COMMANDS"},
		{"CONTROL CENTER · КОМАНДЫ", "CONTROL CENTER · COMMANDS"},
		{"статус доступа", "access status"}, {"список команд", "command list"},
		{"статистика вашего архива", "your archive statistics"}, {"ваши диалоги", "your conversations"},
		{"история вашего диалога", "your conversation history"}, {"медиа вашего диалога", "media from your conversation"},
		{"Доступны только Business-подключения, принадлежащие вашему Telegram-аккаунту.", "Only Business connections belonging to your Telegram account are available."},
		{"приветствие и статус доступа", "welcome message and access status"}, {"общая статистика БД", "overall database statistics"},
		{"ссылка на веб-интерфейс", "web interface link"}, {"список диалогов", "conversation list"},
		{"история сообщений", "message history"}, {"последние фото/видео/файлы", "recent photos/videos/files"},
		{"Собеседник", "Conversation"},
		{"Выберите файл:", "Choose a file:"}, {"нет данных", "no data"},
		{"Чат:", "Chat:"}, {"Удалено сообщение", "Message deleted"},
		{"Изменено сообщение", "Message edited"},

	}
	for _, pair := range replacements { value = strings.ReplaceAll(value, pair[0], pair[1]) }
	return value
}

func loadUserLanguages(ctx context.Context, store *MessageStore) error {
	rows, err := store.db.Query(ctx, `SELECT user_id, language_code FROM bot_subscribers WHERE language_code IN ('ru','en')`)
	if err != nil { return err }
	defer rows.Close()
	for rows.Next() {
		var id int64
		var language string
		if err := rows.Scan(&id, &language); err != nil { return err }
		setCachedUserLanguage(id, language)
	}
	return rows.Err()
}

func persistUserLanguage(ctx context.Context, store *MessageStore, userID int64, language string) error {
	if language != "ru" && language != "en" { return nil }
	_, err := store.db.Exec(ctx, `INSERT INTO bot_subscribers (user_id, language_code, delivery_chat_id, updated_at, last_seen_at)
		VALUES ($1, $2, $1, NOW(), NOW())
		ON CONFLICT (user_id) DO UPDATE SET language_code = EXCLUDED.language_code, updated_at = NOW()`, userID, language)
	if err == nil { setCachedUserLanguage(userID, language) }
	return err
}
