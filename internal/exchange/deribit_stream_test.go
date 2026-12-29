package exchange

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBTCIncrementalGamma(t *testing.T) {
	v, zero := .01, 0.0
	first := deribitTicker{Name: "BTC_USDC-test", Timestamp: time.Now().UnixMilli()}
	first.Greeks.Gamma = &v
	next := deribitTicker{Name: first.Name, Timestamp: first.Timestamp + 1}
	if _, ok := mergeBTCTicker(deribitTicker{}, next, "change"); ok {
		t.Fatal("accepted delta before snapshot")
	}
	got, ok := mergeBTCTicker(first, next, "change")
	if !ok || got.Greeks.Gamma == nil || *got.Greeks.Gamma != v || got.Timestamp != next.Timestamp {
		t.Fatal("unrelated change erased gamma")
	}
	if _, ok = mergeBTCTicker(got, first, "change"); ok {
		t.Fatal("out of order change accepted")
	}
	next.Greeks.Gamma = &zero
	got, ok = mergeBTCTicker(got, next, "change")
	if !ok || *got.Greeks.Gamma != 0 {
		t.Fatal("zero gamma not applied")
	}
}

func TestBTCStreamReusesSocketAndResubscribes(t *testing.T) {
	var connections, removed atomic.Int32
	disconnect := make(chan struct{})
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		n := connections.Add(1)
		requests := make(chan struct{})
		go func() {
			select {
			case <-disconnect:
				if n == 1 {
					_ = conn.Close()
				}
			case <-requests:
			}
		}()
		defer close(requests)
		if n == 2 {
			defer close(stopped)
		}
		for {
			var req struct {
				Method string
				Params struct{ Channels []string }
			}
			if conn.ReadJSON(&req) != nil {
				return
			}
			if req.Method == "public/unsubscribe" {
				removed.Add(int32(len(req.Params.Channels)))
				continue
			}
			for _, ch := range req.Params.Channels {
				name := strings.TrimPrefix(ch, btcChannel)
				if req.Method != "public/subscribe" || name == ch {
					t.Errorf("unexpected subscription %s %s", req.Method, ch)
					return
				}
				for i, kind := range []string{"snapshot", "change"} {
					data := map[string]any{"instrument_name": name, "timestamp": time.Now().UnixMilli(), "type": kind, "greeks": map[string]any{"gamma": int(n)*10 + i}}
					if conn.WriteJSON(map[string]any{"params": map[string]any{"channel": ch, "data": data}}) != nil {
						return
					}
				}
			}
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	c := &DeribitClient{WebSocketURL: "ws" + strings.TrimPrefix(server.URL, "http")}
	c.StartBTCStream(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))
	a, b := "BTC-one", "BTC_USDC-two"
	read := func(name string, want float64) {
		t.Helper()
		got := c.btc.snapshots(ctx, []string{name})[name]
		if got.Greeks.Gamma == nil || *got.Greeks.Gamma != want {
			t.Fatalf("wrong stream value %s want %v: %v", name, want, got)
		}
	}
	read(a, 11)
	read(a, 11)
	read(b, 11)
	if connections.Load() != 1 || removed.Load() != 1 {
		t.Fatal("did not update subscriptions in place")
	}
	close(disconnect)
	for ctx.Err() == nil && connections.Load() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	read(b, 21)
	if connections.Load() != 2 {
		t.Fatalf("connections: %d", connections.Load())
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stream not closed on shutdown")
	}
}
