package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A local wake-up avoids polling on the common path. The database is authoritative,
// so reconnects, process restarts and sends from another replica also work.
type directListener struct {
	wake   chan struct{}
	cancel context.CancelFunc
}

var directWake sync.Map // phone ID -> *directListener

func (h *Handler) putDirect(w http.ResponseWriter, r *http.Request, u auth.User, q phoneRequest) {
	var install pgtype.UUID
	if len(q.DirectInstall) != 36 || install.Scan(q.DirectInstall) != nil || q.Endpoint != "" || q.Auth != "" || q.P256DH != "" {
		http.Error(w, "invalid direct registration", 400)
		return
	}
	var id string
	err := h.pool.QueryRow(r.Context(), `INSERT INTO push_phones(user_id,name,direct_install)
 SELECT $1,$2,$3 WHERE (SELECT count(*) FROM push_phones WHERE user_id=$1 AND direct_install IS DISTINCT FROM $3) < $4
 ON CONFLICT(user_id,direct_install) DO UPDATE SET name=EXCLUDED.name,updated_at=now()
 RETURNING id::text`, u.ID, cleanPhoneName(q.Name), install, maxPhonesPerUser).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "remove a phone in Settings › Notifications first (limit 10)", 409)
		return
	}
	if err != nil {
		http.Error(w, "could not register the phone", 500)
		return
	}
	writeJSON(w, map[string]string{"id": id})
}

func queueDirect(ctx context.Context, pool *pgxpool.Pool, id string, m Message, payload []byte) error {
	event := m.EventID
	if m.Transition == "test" {
		event = ""
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Serialize concurrent tests and alerts so pruning always retains at most 100.
		if _, err := tx.Exec(ctx, `SELECT id FROM push_phones WHERE id=$1 FOR UPDATE`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO direct_push_queue(phone_id,event_id,payload)
    VALUES ($1,NULLIF($2,''),$3) ON CONFLICT(phone_id,event_id) DO NOTHING`, id, event, payload); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM direct_push_queue WHERE phone_id=$1 AND
    (created_at <= now()-interval '24 hours' OR id IN
    (SELECT id FROM direct_push_queue WHERE phone_id=$1 ORDER BY id DESC OFFSET 100))`, id)
		return err
	})
	if err == nil {
		if ch, ok := directWake.Load(id); ok {
			select {
			case ch.(*directListener).wake <- struct{}{}:
			default:
			}
		}
	}
	return err
}

type directMessage struct {
	ID    string          `json:"id"`
	Alert json.RawMessage `json:"alert"`
}

func (h *Handler) directStream(w http.ResponseWriter, r *http.Request) {
	u, ok := h.user(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	// Administering another person's phone never grants access to its stream.
	owner := func(ctx context.Context) bool {
		var valid bool
		return h.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM push_phones WHERE id::text=$1 AND user_id=$2 AND direct_install IS NOT NULL)`, id, u.ID).Scan(&valid) == nil && valid
	}
	if !owner(r.Context()) {
		http.Error(w, "phone not found", 404)
		return
	}
	cookie, _ := r.Cookie(auth.SessionCookieName)
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(128)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	wake := make(chan struct{}, 1)
	listener := &directListener{wake: wake, cancel: cancel}
	// A phone can reconnect before TCP detects that its old connection died.
	if old, ok := directWake.Swap(id, listener); ok {
		old.(*directListener).cancel()
	}
	defer directWake.CompareAndDelete(id, listener)
	// Keep reading even while idle so the client's ping frames get a pong.
	acks := make(chan string)
	go func() {
		defer cancel()
		for {
			var ack struct {
				ID string `json:"ack"`
			}
			if wsjson.Read(ctx, ws, &ack) != nil {
				return
			}
			select {
			case acks <- ack.ID:
			case <-ctx.Done():
				return
			}
		}
	}()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if current, err := h.auth.Authenticate(ctx, cookie.Value); err != nil || current.ID != u.ID || !owner(ctx) {
			return
		}
		var msg directMessage
		err := h.pool.QueryRow(ctx, `SELECT id::text,payload FROM direct_push_queue
    WHERE phone_id=$1 AND created_at > now()-interval '24 hours' ORDER BY id LIMIT 1`, id).Scan(&msg.ID, &msg.Alert)
		if errors.Is(err, pgx.ErrNoRows) {
			select {
			case <-ctx.Done():
				return
			case <-acks:
				return
			case <-wake:
			case <-ticker.C:
			}
			continue
		}
		if err != nil || !sendDirect(ctx, ws, msg, acks) {
			return
		}
		if _, err = h.pool.Exec(ctx, `WITH received AS (DELETE FROM direct_push_queue WHERE phone_id=$1 AND id=$2 RETURNING phone_id)
    UPDATE push_phones SET last_success_at=now(),last_error=NULL WHERE id IN (SELECT phone_id FROM received)`, id, msg.ID); err != nil {
			return
		}
	}
}

func sendDirect(ctx context.Context, ws *websocket.Conn, msg directMessage, acks <-chan string) bool {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if wsjson.Write(ctx, ws, msg) != nil {
		return false
	}
	select {
	case ack := <-acks:
		return ack == msg.ID
	case <-ctx.Done():
		return false
	}
}
