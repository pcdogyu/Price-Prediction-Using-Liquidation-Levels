package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/coinglass"
	tvbotconfig "github.com/pcdogyu/price-prediction-liquidation-levels/internal/tvbotconfig"
)

type quantGlassCaptureFailureRuntime struct {
	slots  int
	slot   time.Time
	result coinglass.Result
}

func (q *quantGlassCaptureFailureRuntime) QuantGlassSettings(string, *tvbotconfig.QuantGlassConfig) (tvbotconfig.QuantGlassConfig, error) {
	return tvbotconfig.QuantGlassConfig{}, nil
}
func (q *quantGlassCaptureFailureRuntime) QuantGlassActive(context.Context) bool { return true }
func (q *quantGlassCaptureFailureRuntime) RunQuantGlassSlot(_ context.Context, slot time.Time, result coinglass.Result) {
	q.slots++
	q.slot = slot
	q.result = result
}

func TestQuantGlassCaptureFailureStillDispatchesSlot(t *testing.T) {
	badChrome := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer badChrome.Close()
	q := &quantGlassCaptureFailureRuntime{}
	s := &Server{cg: coinglass.New(badChrome.URL, t.TempDir()), quantGlass: q, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	slot := time.Now().UTC()
	s.captureQuantGlassSlot(context.Background(), slot)
	if q.slots != 1 || !q.slot.Equal(slot) || !q.result.CapturedAt.IsZero() {
		t.Fatalf("slot not dispatched without fresh map: %+v", q)
	}
	s.captureQuantGlassSlot(context.Background(), time.Time{})
	if q.slots != 1 {
		t.Fatal("non-trading background capture dispatched an order slot")
	}
}
