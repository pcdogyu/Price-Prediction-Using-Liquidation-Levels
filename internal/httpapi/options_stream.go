package httpapi

import (
	"bufio"
	"encoding/json"
	"net/http"
	"time"

	"github.com/pcdogyu/price-prediction-liquidation-levels/internal/domain"
)

// A buffered stream can still return a normal error until the first write.
type optionsResponse struct {
	http.ResponseWriter
	started bool
}

func (w *optionsResponse) Write(p []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(p)
}

// Open the final array of a JSON object without building it in memory. The
// metadata types omit nil slices, while real empty series are always sent as [].
func startOptionsArray(out *bufio.Writer, metadata any, name string) error {
	header, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	out.Write(header[:len(header)-1])
	_, err = out.WriteString(`,"` + name + `":[`)
	return err
}

// Join batches without sending their surrounding array brackets.
func writeOptionBatch(out *bufio.Writer, first *bool, points any) error {
	block, err := json.Marshal(points)
	if err != nil {
		return err
	}
	if !*first {
		out.WriteByte(',')
	}
	*first = false
	_, err = out.Write(block[1 : len(block)-1])
	return err
}

// Compact requests retain every minute and the quality and contract flags
// needed to distinguish real zero crossings from changes in the sample.
func (s *Server) streamOptions(w http.ResponseWriter, r *http.Request, view domain.OptionsView, since time.Time, compact bool) error {
	from := view.From
	if since.After(from) {
		from = since
	}
	if view.AvailableFrom == nil {
		from = view.To
	} else if view.AvailableFrom.After(from) {
		from = *view.AvailableFrom
	}

	w.Header().Set("Content-Type", "application/json")
	out := bufio.NewWriterSize(w, 64*1024)
	out.WriteString(`{"data":`)
	series := view.Series
	view.Series = nil
	if err := startOptionsArray(out, view, "series"); err != nil {
		return err
	}
	for i, item := range series {
		if i > 0 {
			out.WriteByte(',')
		}
		if err := startOptionsArray(out, item, "points"); err != nil {
			return err
		}
		first := true
		err := s.svc.WalkOptionGamma(r.Context(), item.Symbol, from, view.To, func(batch []domain.OptionGammaPoint) error {
			var points any = batch
			if compact {
				type sample struct {
					Time          time.Time `json:"time"`
					Gamma         *float64  `json:"gamma"`
					Invalid       bool      `json:"invalid,omitempty"`
					USDCContracts int       `json:"usdc_contracts,omitempty"`
				}
				values := make([]sample, len(batch))
				for j, p := range batch {
					values[j] = sample{Time: p.Time, Gamma: p.Gamma, Invalid: p.State != "ok", USDCContracts: p.USDCContracts}
				}
				points = values
			}
			return writeOptionBatch(out, &first, points)
		})
		if err != nil {
			return err
		}
		out.WriteString("]}")
	}
	out.WriteByte(']')
	if r.URL.Query().Get("btc_price") == "1" {
		out.WriteString(`,"btc_opens":[`)
		first := true
		err := s.svc.WalkBTCOpens(r.Context(), from, view.To, func(batch [][2]float64) error {
			return writeOptionBatch(out, &first, batch)
		})
		if err != nil {
			return err
		}
		out.WriteByte(']')
	}
	out.WriteString(`},"sources":`)
	if err := json.NewEncoder(out).Encode(s.svc.Health()); err != nil {
		return err
	}
	out.WriteByte('}')
	return out.Flush()
}
