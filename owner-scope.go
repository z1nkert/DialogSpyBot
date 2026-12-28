package main

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// These read methods scope ordinary users to Business connections whose
// registered owner_user_id matches the Telegram user issuing the command.
// Connections without a verified business_accounts owner are intentionally
// excluded from guest access.
func (ms *MessageStore) CountForOwner(ctx context.Context, ownerUserID int64) (int, error) {
	var total int
	err := ms.db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM messages m
		JOIN business_accounts ba
		  ON ba.business_connection_id = m.business_connection_id
		WHERE ba.owner_user_id = $1
		  AND ba.is_enabled = TRUE
	`, ownerUserID).Scan(&total)
	return total, err
}

func (ms *MessageStore) CountConversationsForOwner(ctx context.Context, ownerUserID int64) (int, error) {
	var total int
	err := ms.db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM conversations c
		JOIN business_accounts ba
		  ON ba.business_connection_id = c.business_connection_id
		WHERE ba.owner_user_id = $1
		  AND ba.is_enabled = TRUE
	`, ownerUserID).Scan(&total)
	return total, err
}

func (ms *MessageStore) ListConversationsForOwner(
	ctx context.Context,
	ownerUserID int64,
	limit int,
) ([]ConversationSummary, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 500 {
		limit = 500
	}

	rows, err := ms.db.Query(ctx, `
		SELECT
			c.id,
			c.business_connection_id,
			c.chat_id,
			c.chat_title,
			COALESCE(c.chat_username, ''),
			COALESCE(stats.message_count, 0),
			COALESCE(stats.media_count, 0),
			stats.last_message_at,
			COALESCE(last_message.preview, '')
		FROM conversations c
		JOIN business_accounts ba
		  ON ba.business_connection_id = c.business_connection_id
		LEFT JOIN LATERAL (
			SELECT
				COUNT(*) AS message_count,
				COUNT(*) FILTER (WHERE m.media_type IS NOT NULL) AS media_count,
				MAX(m.updated_at) AS last_message_at
			FROM messages m
			WHERE m.conversation_id = c.id
		) AS stats ON TRUE
		LEFT JOIN LATERAL (
			SELECT
				CASE
					WHEN m.is_deleted THEN '[deleted]'
					WHEN m.text <> '' THEN LEFT(m.text, 80)
					WHEN m.caption <> '' THEN LEFT(m.caption, 80)
					WHEN m.media_type IS NOT NULL THEN '[' || m.media_type || ']'
					ELSE '[empty]'
				END AS preview
			FROM messages m
			WHERE m.conversation_id = c.id
			ORDER BY m.updated_at DESC, m.id DESC
			LIMIT 1
		) AS last_message ON TRUE
		WHERE ba.owner_user_id = $1
		  AND ba.is_enabled = TRUE
		ORDER BY stats.last_message_at DESC NULLS LAST, c.updated_at DESC
		LIMIT $2
	`, ownerUserID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ConversationSummary
	for rows.Next() {
		var item ConversationSummary
		var messageCount, mediaCount int64
		if err := rows.Scan(
			&item.ID,
			&item.BusinessConnection,
			&item.ChatID,
			&item.ChatTitle,
			&item.ChatUsername,
			&messageCount,
			&mediaCount,
			&item.LastMessageAt,
			&item.LastPreview,
		); err != nil {
			return nil, err
		}
		item.MessageCount = int(messageCount)
		item.MediaCount = int(mediaCount)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (ms *MessageStore) ConversationByIDForOwner(
	ctx context.Context,
	conversationID int64,
	ownerUserID int64,
) (ConversationSummary, bool, error) {
	row := ms.db.QueryRow(ctx, `
		SELECT
			c.id,
			c.business_connection_id,
			c.chat_id,
			c.chat_title,
			COALESCE(c.chat_username, ''),
			COALESCE(stats.message_count, 0),
			COALESCE(stats.media_count, 0),
			stats.last_message_at,
			COALESCE(last_message.preview, '')
		FROM conversations c
		JOIN business_accounts ba
		  ON ba.business_connection_id = c.business_connection_id
		LEFT JOIN LATERAL (
			SELECT
				COUNT(*) AS message_count,
				COUNT(*) FILTER (WHERE m.media_type IS NOT NULL) AS media_count,
				MAX(m.updated_at) AS last_message_at
			FROM messages m
			WHERE m.conversation_id = c.id
		) AS stats ON TRUE
		LEFT JOIN LATERAL (
			SELECT
				CASE
					WHEN m.is_deleted THEN '[deleted]'
					WHEN m.text <> '' THEN LEFT(m.text, 80)
					WHEN m.caption <> '' THEN LEFT(m.caption, 80)
					WHEN m.media_type IS NOT NULL THEN '[' || m.media_type || ']'
					ELSE '[empty]'
				END AS preview
			FROM messages m
			WHERE m.conversation_id = c.id
			ORDER BY m.updated_at DESC, m.id DESC
			LIMIT 1
		) AS last_message ON TRUE
		WHERE c.id = $1
		  AND ba.owner_user_id = $2
		  AND ba.is_enabled = TRUE
		LIMIT 1
	`, conversationID, ownerUserID)

	var item ConversationSummary
	var messageCount, mediaCount int64
	err := row.Scan(
		&item.ID,
		&item.BusinessConnection,
		&item.ChatID,
		&item.ChatTitle,
		&item.ChatUsername,
		&messageCount,
		&mediaCount,
		&item.LastMessageAt,
		&item.LastPreview,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ConversationSummary{}, false, nil
		}
		return ConversationSummary{}, false, err
	}
	item.MessageCount = int(messageCount)
	item.MediaCount = int(mediaCount)
	return item, true, nil
}

func (ms *MessageStore) HasEnabledBusinessAccountForOwner(
	ctx context.Context,
	businessConnectionID string,
	ownerUserID int64,
) (bool, error) {
	var exists bool
	err := ms.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM business_accounts
			WHERE business_connection_id = $1
			  AND owner_user_id = $2
			  AND is_enabled = TRUE
		)
	`, strings.TrimSpace(businessConnectionID), ownerUserID).Scan(&exists)
	return exists, err
}
