package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// TelegramLink ties a Telegram chat to a conversation (migration 0008).
type TelegramLink struct {
	ChatID         int64
	ConversationID string
	LastSeq        int64
}

// LinkTelegram makes chatID follow convID, replacing older links of either.
// Delivery starts with what the customer has not answered yet: the messages
// after their last one (for a new conversation, the opener). startMsg is the
// message id of the customer's /start; one that was handled before changes
// nothing.
func LinkTelegram(ctx context.Context, tx pgx.Tx, chatID, startMsg int64, convID string, now time.Time) error {
	var seen bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM telegram_links WHERE chat_id = $1 AND start_msg >= $2)`, chatID, startMsg).Scan(&seen); err != nil {
		return fmt.Errorf("store: telegram link: %w", err)
	}
	if seen {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM telegram_links WHERE chat_id = $1 OR conversation_id = $2::uuid`, chatID, convID); err != nil {
		return fmt.Errorf("store: telegram link: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO telegram_links (chat_id, conversation_id, last_seq, linked_at, start_msg)
		SELECT $1, $2::uuid, coalesce(max(seq) FILTER (WHERE direction = 'in'), 0), $3, $4 FROM messages WHERE conversation_id = $2::uuid`,
		chatID, convID, now, startMsg); err != nil {
		return fmt.Errorf("store: telegram link: %w", err)
	}
	// Eval conversations keep their channel: it decides how far a STOP reaches.
	if _, err := tx.Exec(ctx, `UPDATE conversations SET channel = 'telegram' WHERE id = $1::uuid AND channel = 'webchat'`, convID); err != nil {
		return fmt.Errorf("store: telegram link: %w", err)
	}
	return nil
}

// TelegramConversation returns the conversation chatID follows (ErrNotFound).
func TelegramConversation(ctx context.Context, q DBTX, chatID int64) (string, error) {
	var id string
	if err := q.QueryRow(ctx, `SELECT conversation_id::text FROM telegram_links WHERE chat_id = $1`, chatID).Scan(&id); err != nil {
		return "", NotFound(err)
	}
	return id, nil
}

// TelegramPending lists the live links with undelivered messages; convID ""
// means all.
func TelegramPending(ctx context.Context, q DBTX, convID string) ([]TelegramLink, error) {
	rows, err := q.Query(ctx, `SELECT l.chat_id, l.conversation_id::text, l.last_seq FROM telegram_links l
		WHERE NOT l.dead AND ($1 = '' OR l.conversation_id::text = $1)
		  AND EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id = l.conversation_id AND m.seq > l.last_seq
		              AND m.direction = 'out' AND m.status = 'sent')
		ORDER BY l.linked_at`, convID)
	if err != nil {
		return nil, fmt.Errorf("store: telegram pending: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[TelegramLink])
	if err != nil {
		return nil, fmt.Errorf("store: telegram pending: %w", err)
	}
	return out, nil
}

// TelegramDelivered records that everything up to seq reached chatID.
func TelegramDelivered(ctx context.Context, q DBTX, chatID, seq int64) error {
	if _, err := q.Exec(ctx, `UPDATE telegram_links SET last_seq = greatest(last_seq, $2) WHERE chat_id = $1`, chatID, seq); err != nil {
		return fmt.Errorf("store: telegram delivered: %w", err)
	}
	return nil
}

// TelegramDead stops delivery to a chat that blocked the bot.
func TelegramDead(ctx context.Context, q DBTX, chatID int64) error {
	if _, err := q.Exec(ctx, `UPDATE telegram_links SET dead = true WHERE chat_id = $1`, chatID); err != nil {
		return fmt.Errorf("store: telegram dead: %w", err)
	}
	return nil
}
