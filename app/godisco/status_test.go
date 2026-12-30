package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

const (
	opHeartbeat      = 1
	opIdentify       = 2
	opStatusUpdate   = 3
	opInvalidSession = 9
)

type packet struct {
	Op   int             `json:"op"`
	Data json.RawMessage `json:"d"`
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// fakeGateway returns a session wired to a local websocket, and the server end
// of that connection once the session opens it.
func fakeGateway(t *testing.T) (*discordgo.Session, <-chan *websocket.Conn) {
	t.Helper()
	conns := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		if err := c.WriteJSON(map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 60000}}); err != nil {
			t.Error(err)
		}
		conns <- c
	}))
	t.Cleanup(srv.Close)

	dg, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	dg.ShouldReconnectOnError = false
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	dg.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		_, err := rec.WriteString(`{"url":"` + url + `"}`)
		return rec.Result(), err
	})}
	return dg, conns
}

func expect(t *testing.T, c *websocket.Conn, op int) json.RawMessage {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	p := packet{Op: opHeartbeat}
	for p.Op == opHeartbeat {
		if err := c.ReadJSON(&p); err != nil {
			t.Fatalf("waiting for op %d: %v", op, err)
		}
	}
	if p.Op != op {
		t.Fatalf("got op %d, want %d", p.Op, op)
	}
	return p.Data
}

func TestStatusIsSentOnEveryNewSession(t *testing.T) {
	dg, conns := fakeGateway(t)
	addStatusHandler(dg, zap.NewNop().Sugar(), "the lobby", "watching")

	opened := make(chan error, 1)
	go func() { opened <- dg.Open() }()
	c := <-conns
	ready := map[string]any{"op": 0, "s": 1, "t": "READY", "d": map[string]any{"session_id": "s", "user": map[string]any{"id": "1"}}}

	for session := range 2 {
		if session > 0 {
			if err := c.WriteJSON(map[string]any{"op": opInvalidSession, "d": false}); err != nil {
				t.Fatal(err)
			}
		}
		expect(t, c, opIdentify)
		if err := c.WriteJSON(ready); err != nil {
			t.Fatal(err)
		}
		if session == 0 {
			if err := <-opened; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = dg.Close() })
		}

		var got struct {
			Activities []struct {
				Name string                 `json:"name"`
				Type discordgo.ActivityType `json:"type"`
			} `json:"activities"`
		}
		if err := json.Unmarshal(expect(t, c, opStatusUpdate), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Activities) != 1 || got.Activities[0].Name != "the lobby" || got.Activities[0].Type != discordgo.ActivityTypeWatching {
			t.Fatalf("session %d: activities = %+v", session, got.Activities)
		}
	}
}
