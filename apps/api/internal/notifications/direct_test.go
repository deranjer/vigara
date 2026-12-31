package notifications

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/deranjer/vigara/apps/api/internal/auth"
	"github.com/deranjer/vigara/apps/api/internal/db"
)

func TestDirectDelivery(t *testing.T) {
	p := notificationTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	service := auth.NewService(p, db.New(p))
	session, err := service.CreateFirstUser(ctx, "notify-admin", "Admin", "correct horse battery staple", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(p, service, nil)
	mux := http.NewServeMux()
	h.Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	cookie := &http.Cookie{Name: auth.SessionCookieName, Value: session.Token}
	for range 2 {
		r := httptest.NewRequest("PUT", "/api/notifications/phones", strings.NewReader(`{"directInstall":"e246bdcd-500e-4733-845d-6e498ee12603","name":"Pixel"}`))
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	phones, err := h.phones(ctx, session.User)
	if err != nil || len(phones) != 1 || !phones[0].Direct {
		t.Fatalf("phones %v: %v", phones, err)
	}
	id := phones[0].ID
	path := server.URL + "/api/notifications/phones/" + id + "/stream"
	if _, resp, err := websocket.Dial(ctx, path, nil); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatal("expected login required")
	}
	var other string
	if err := p.QueryRow(ctx, `WITH u AS (INSERT INTO users(username,display_name,password_hash) VALUES('second','Second','unused') RETURNING id)
 INSERT INTO push_phones(user_id,name,direct_install) SELECT id,'Second',gen_random_uuid() FROM u RETURNING id::text`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	otherPath := strings.Replace(path, id, other, 1)
	if _, resp, err := websocket.Dial(ctx, otherPath, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie.String()}}}); err == nil || resp == nil || resp.StatusCode != 404 {
		t.Fatal("admin must not read another user's alerts")
	}
	if _, err := p.Exec(ctx, "DELETE FROM push_phones WHERE id=$1", other); err != nil {
		t.Fatal(err)
	}
	connect := func() *websocket.Conn {
		c, _, err := websocket.Dial(ctx, path, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie.String()}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		return c
	}
	send := func(event string) {
		if err := PushDestination(p, nil, nil).Send(ctx, Message{EventID: event, Transition: "firing", RuleName: "Server down"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Exec(ctx, `INSERT INTO direct_push_queue(phone_id,payload,created_at) VALUES($1,'{}',now()-interval '25 hours')`, id); err != nil {
		t.Fatal(err)
	}
	send("one")
	send("one")
	assertInt(t, p, "SELECT count(*) FROM direct_push_queue", 1)
	read := func(c *websocket.Conn) string {
		var msg directMessage
		if err := wsjson.Read(ctx, c, &msg); err != nil || msg.ID == "" || !strings.Contains(string(msg.Alert), "Server down") {
			t.Fatalf("message %s: %v", msg.Alert, err)
		}
		return msg.ID
	}
	c := connect()
	first := read(c)
	c.CloseNow()
	c = connect()
	if read(c) != first {
		t.Fatal("unacknowledged alert was lost")
	}
	if err := wsjson.Write(ctx, c, map[string]string{"ack": first}); err != nil {
		t.Fatal(err)
	}
	send("two")
	if read(c) == first {
		t.Fatal("acknowledged alert repeated")
	}
	assertInt(t, p, "SELECT count(*) FROM direct_push_queue", 1)
	assertInt(t, p, "SELECT count(*) FROM push_phones WHERE last_success_at IS NOT NULL", 1)
	c.CloseNow()
	if _, err := p.Exec(ctx, `INSERT INTO direct_push_queue(phone_id,payload) SELECT $1,'{}' FROM generate_series(1,100)`, id); err != nil {
		t.Fatal(err)
	}
	send("latest")
	assertInt(t, p, "SELECT count(*) FROM direct_push_queue", 100)
	assertInt(t, p, "SELECT count(*) FROM direct_push_queue WHERE event_id='latest'", 1)
	if _, err := p.Exec(ctx, "DELETE FROM push_phones"); err != nil {
		t.Fatal(err)
	}
	assertInt(t, p, "SELECT count(*) FROM direct_push_queue", 0)
}
