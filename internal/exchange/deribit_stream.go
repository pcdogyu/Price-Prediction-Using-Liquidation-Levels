package exchange

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// The service owns the connection. Minute requests only change the desired
// contracts and read a consistent snapshot, never cancel the reader.
type btcTickerStream struct {
	url     string
	log     *slog.Logger
	mu      sync.Mutex
	wanted  map[string]bool
	values  map[string]deribitTicker
	changed chan struct{}
	updates uint64
}

func (c *DeribitClient) StartBTCStream(ctx context.Context, log *slog.Logger) {
	s := &btcTickerStream{url: c.WebSocketURL, log: log, changed: make(chan struct{}, 1)}
	c.btc = s
	go s.run(ctx)
}

func (s *btcTickerStream) snapshots(ctx context.Context, names []string) map[string]deribitTicker {
	if len(names) == 0 {
		return nil
	}
	want := make(map[string]bool, len(names))
	for _, name := range names {
		want[name] = true
	}
	s.mu.Lock()
	s.wanted = want
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
	// Leave time for the original individual batch snapshots during outages.
	wait, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		s.mu.Lock()
		ready := true
		cutoff := time.Now().Add(-2 * time.Minute).UnixMilli()
		for _, name := range names {
			t := s.values[name]
			if t.Timestamp < cutoff || t.Greeks.Gamma == nil {
				ready = false
				break
			}
		}
		if ready {
			out := maps.Clone(s.values)
			updates := s.updates
			s.mu.Unlock()
			s.log.Info("Deribit BTC stream sampled", "contracts", len(names), "updates", updates)
			return out
		}
		s.mu.Unlock()
		select {
		case <-wait.Done():
			if ctx.Err() == nil {
				s.log.Warn("Deribit BTC stream incomplete, requesting fresh snapshots")
			}
			return nil
		case <-poll.C:
		}
	}
}

func (s *btcTickerStream) run(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-s.changed:
	}
	backoff := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		err := s.session(ctx)
		s.mu.Lock()
		s.values = nil // no deltas may cross a connection boundary
		s.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		s.log.Warn("Deribit BTC stream disconnected", "error", err, "retry", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

const btcChannel = "incremental_ticker."

func (s *btcTickerStream) session(ctx context.Context) error {
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, s.url, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	s.mu.Lock()
	s.values = make(map[string]deribitTicker)
	s.updates = 0
	s.mu.Unlock()
	s.log.Info("Deribit BTC stream connected")
	active := map[string]time.Time{}
	id := 0
	syncChannels := func() error {
		s.mu.Lock()
		wanted := s.wanted
		var remove, add []string
		for name, subscribed := range active {
			v := s.values[name]
			// A second refresh can arrive before the first snapshot. Allow
			// an in-flight subscription to finish rather than cancelling it.
			stale := v.Greeks.Gamma == nil || time.Since(time.UnixMilli(v.Timestamp)) > 100*time.Second
			if !wanted[name] || (stale && time.Since(subscribed) > 12*time.Second) {
				remove = append(remove, btcChannel+name)
				delete(active, name)
				delete(s.values, name)
			}
		}
		for name := range wanted {
			if _, exists := active[name]; !exists {
				add = append(add, btcChannel+name)
				active[name] = time.Now()
			}
		}
		s.mu.Unlock()
		send := func(method string, channels []string) error {
			for batch := range slices.Chunk(channels, deribitTickerBatchSize) {
				id++
				if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
					return err
				}
				if err := conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": map[string]any{"channels": batch}}); err != nil {
					return err
				}
			}
			return nil
		}
		if err := send("public/unsubscribe", remove); err != nil {
			return err
		}
		return send("public/subscribe", add)
	}
	if err := syncChannels(); err != nil {
		return err
	}
	// A quiet market must not block new subscriptions. Join the reader
	// before resetting the cache or starting another session.
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- s.readUpdates(conn)
	}()
	defer func() {
		_ = conn.Close()
		<-done
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			return err
		case <-s.changed:
			if err := syncChannels(); err != nil {
				return err
			}
		}
	}
}

func (s *btcTickerStream) readUpdates(conn *websocket.Conn) error {
	for {
		// A full BTC chain normally sends many ticks per second.
		if err := conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
			return err
		}
		var event struct {
			Error  *struct{ Code int } `json:"error"`
			Params struct {
				Channel string `json:"channel"`
				Data    struct {
					deribitTicker
					Type string `json:"type"`
				} `json:"data"`
			} `json:"params"`
		}
		if err := conn.ReadJSON(&event); err != nil {
			return err
		}
		if event.Error != nil {
			return fmt.Errorf("Deribit subscription error %d", event.Error.Code)
		}
		data := event.Params.Data
		if event.Params.Channel != btcChannel+data.Name {
			continue
		}
		s.mu.Lock()
		if next, ok := mergeBTCTicker(s.values[data.Name], data.deribitTicker, data.Type); ok && s.wanted[data.Name] {
			s.values[data.Name] = next
			s.updates++
		}
		s.mu.Unlock()
	}
}

// Changes can contain just a bid or an IV. Keep the last Gamma until it
// changes explicitly, but never merge a change without an initial snapshot.
func mergeBTCTicker(prev, next deribitTicker, kind string) (deribitTicker, bool) {
	if next.Timestamp <= 0 || next.Timestamp < prev.Timestamp || next.Timestamp > time.Now().Add(time.Minute).UnixMilli() {
		return prev, false
	}
	switch kind {
	case "snapshot":
	case "change":
		if prev.Name != next.Name || prev.Timestamp == 0 {
			return prev, false
		}
		if next.Greeks.Gamma == nil {
			next.Greeks.Gamma = prev.Greeks.Gamma
		}
	default:
		return prev, false
	}
	return next, true
}
