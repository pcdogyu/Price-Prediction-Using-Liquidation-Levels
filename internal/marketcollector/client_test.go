package marketcollector

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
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

func TestCollectorNegotiatesCompactTradesWithoutChangingOtherEvents(t *testing.T) {
	server := NewServer("", nil, nil)
	legacy := &serverClient{send: make(chan []byte, 4), done: make(chan struct{})}
	compact := &serverClient{send: make(chan []byte, 4), done: make(chan struct{})}
	sub := Subscription{Liquidations: true, AggregateSymbols: []string{"BTCUSDT"}, DepthSymbols: []string{"BTCUSDT"}}
	server.clients[legacy] = sub.normalized()
	sub.CompactTrades = true
	server.clients[compact] = sub.normalized()

	at := time.UnixMilli(1797000000123).UTC()
	events := []Event{
		{Type: eventAggregate, Symbol: "BTCUSDT", AggregateTrade: &domain.AggregateTrade{ID: 42, Symbol: "BTCUSDT", Time: at, Price: 97876.52, Quantity: 0.041, BuyerIsMaker: true}},
		{Type: eventAggregate, Symbol: "BTCUSDT", AggregateTrade: &domain.AggregateTrade{ID: 43, Symbol: "BTCUSDT", Time: at.Add(time.Nanosecond), Price: 97876.51, Quantity: 0.001}},
		{Type: eventLiquidation, Symbol: "BTCUSDT", Liquidation: &domain.LiquidationEvent{ID: "liq-44", Exchange: "binance", Symbol: "BTCUSDT", EventTime: at, ReceivedAt: at, Price: 97876.50, Quantity: 1.24}},
		{Type: eventBook, Symbol: "BTCUSDT", Book: &domain.BookSnapshot{Symbol: "BTCUSDT", Time: at, Sequence: 45, Bids: []domain.DepthLevel{{Price: 97876.49, Quantity: 1.5}}}},
	}
	for _, event := range events {
		if err := server.broadcast(event); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range events {
		var packets [2][]byte
		for j, client := range []*serverClient{legacy, compact} {
			select {
			case packets[j] = <-client.send:
			default:
				t.Fatalf("missing event %d for client %d", i, j)
			}
			var decoded collectorMessage
			if err := json.Unmarshal(packets[j], &decoded); err != nil || !reflect.DeepEqual(decoded.event(), want) {
				t.Fatalf("event %d client %d: got %+v, want %+v, err=%v", i, j, decoded.event(), want, err)
			}
		}
		if i == 0 && len(packets[1]) >= len(packets[0]) {
			t.Fatal("the opted-in client did not receive a compact trade")
		}
		if i > 0 && !bytes.Equal(packets[0], packets[1]) {
			t.Fatalf("event %d must keep its original wire format", i)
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
		if req.Type != requestSubscribe || !req.Subscription.CompactTrades || !req.Subscription.Liquidations || len(req.Subscription.AggregateSymbols) != 1 || req.Subscription.AggregateSymbols[0] != "ETHUSDT" {
			return
		}
		close(accepted)
		encoder := json.NewEncoder(conn)
		if err := encoder.Encode(Event{Type: eventAggregate, Symbol: "ETHUSDT", AggregateTrade: &domain.AggregateTrade{ID: 42, Symbol: "ETHUSDT", Price: 2000, Quantity: 1, Time: time.Now().UTC()}}); err != nil {
			return
		}
		if err := encoder.Encode(compactTrade{ID: 43, TradeSymbol: "ETHUSDT", TimeMS: time.Now().UnixMilli(), Price: 2000, Quantity: 1}); err != nil {
			return
		}
		_ = encoder.Encode(Event{Type: eventLiquidation, Symbol: "ETHUSDT", Liquidation: &domain.LiquidationEvent{ID: "liquidation-43", Symbol: "ETHUSDT"}})
		// The last event must reach the handler even when EOF is already pending.
	}()

	events := make(chan string, 3)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := NewClient(socket, exchange.NewHealthRegistry(), nil)
	go client.Run(ctx, Subscription{Liquidations: true, AggregateSymbols: []string{"ETHUSDT"}}, Handler{
		AggregateTrade: func(_ context.Context, trade domain.AggregateTrade) error {
			events <- trade.Symbol + ":" + strconv.FormatInt(trade.ID, 10)
			return nil
		},
		Liquidation: func(_ context.Context, event domain.LiquidationEvent) error {
			events <- event.Symbol + ":" + event.ID
			return nil
		},
	})

	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("collector client did not send subscription")
	}
	for _, want := range []string{"ETHUSDT:42", "ETHUSDT:43", "ETHUSDT:liquidation-43"} {
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("event=%q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("collector client did not deliver %q", want)
		}
	}
}
