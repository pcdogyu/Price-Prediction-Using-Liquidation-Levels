package marketcollector

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/exchange"
)

func TestSubscriptionNormalizesAndDeduplicatesSymbols(t *testing.T) {
	got := (Subscription{AggregateSymbols: []string{" ethusdt ", "BTCUSDT", "ETHUSDT", "USDT", "bad-usdt"}}).normalized()
	want := []string{"BTCUSDT", "ETHUSDT"}
	if len(got.AggregateSymbols) != len(want) {
		t.Fatalf("symbols=%v, want %v", got.AggregateSymbols, want)
	}
	for i := range want {
		if got.AggregateSymbols[i] != want[i] {
			t.Fatalf("symbols=%v, want %v", got.AggregateSymbols, want)
		}
	}
}

func TestCollectorBroadcastQueuesFramedTradesInOrder(t *testing.T) {
	server := NewServer("", nil, nil)
	first := &serverClient{send: make(chan []byte, 2), done: make(chan struct{})}
	second := &serverClient{send: make(chan []byte, 2), done: make(chan struct{})}
	server.clients[first] = Subscription{AggregateSymbols: []string{"BTCUSDT"}}
	server.clients[second] = Subscription{AggregateSymbols: []string{"BTCUSDT"}}
	for _, id := range []int64{41, 42} {
		if err := server.broadcast(Event{Type: eventAggregate, AggregateTrade: &domain.AggregateTrade{ID: id, Symbol: "BTCUSDT"}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, client := range []*serverClient{first, second} {
		for _, id := range []int64{41, 42} {
			select {
			case frame := <-client.send:
				var event Event
				if err := json.Unmarshal(frame, &event); err != nil || frame[len(frame)-1] != '\n' || event.AggregateTrade == nil || event.AggregateTrade.ID != id {
					t.Fatalf("expected newline-framed trade %d, frame=%q err=%v", id, frame, err)
				}
			default:
				t.Fatalf("missing queued trade %d", id)
			}
		}
	}
}

func TestClientReceivesEventsFromCollectorSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-domain socket integration test requires Linux socket path semantics")
	}
	socket := filepath.Join(os.TempDir(), "mc-test-"+strconv.FormatInt(time.Now().UnixNano(), 10)+".sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	defer os.Remove(socket)

	accepted := make(chan struct{})
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		decoder := json.NewDecoder(bufio.NewReader(conn))
		var req request
		if decoder.Decode(&req) != nil {
			return
		}
		if req.Type != requestSubscribe || len(req.Subscription.AggregateSymbols) != 1 || req.Subscription.AggregateSymbols[0] != "ETHUSDT" {
			return
		}
		close(accepted)
		event := Event{Type: eventAggregate, Symbol: "ETHUSDT", AggregateTrade: &domain.AggregateTrade{ID: 42, Symbol: "ETHUSDT", Price: 2000, Quantity: 1, Time: time.Now().UTC()}}
		payload, _ := json.Marshal(event)
		_, _ = conn.Write(append(payload, '\n'))
	}()

	trades := make(chan domain.AggregateTrade, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := NewClient(socket, exchange.NewHealthRegistry(), nil)
	go client.Run(ctx, Subscription{AggregateSymbols: []string{"ETHUSDT"}}, Handler{AggregateTrade: func(_ context.Context, trade domain.AggregateTrade) error {
		trades <- trade
		return nil
	}})

	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("collector client did not send subscription")
	}
	select {
	case trade := <-trades:
		if trade.ID != 42 || trade.Symbol != "ETHUSDT" {
			t.Fatalf("trade=%+v", trade)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("collector client did not deliver aggregate trade")
	}
}
