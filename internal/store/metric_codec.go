package store

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"fmt"
	"io"
	"sync"
)

// This dictionary is part of the v1 on-disk format. Never edit it in place.
//
//go:embed metric_dictionary.txt
var metricDictionaryFile []byte

var metricDictionary = bytes.TrimSpace(metricDictionaryFile)

const metricZlibV1 byte = 1
const maxCompressedMetricInput = 1 << 20

var metricWriters = sync.Pool{New: func() any {
	w, err := zlib.NewWriterLevelDict(io.Discard, 3, metricDictionary)
	if err != nil {
		panic(err)
	}
	return w
}}
var metricReaders sync.Pool

func encodeMetric(raw []byte) ([]byte, error) {
	if len(raw) > maxCompressedMetricInput {
		return raw, nil
	}
	var buf bytes.Buffer
	buf.WriteByte(metricZlibV1)
	w := metricWriters.Get().(*zlib.Writer)
	w.Reset(&buf)
	if _, err := w.Write(raw); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	metricWriters.Put(w)
	if buf.Len() >= len(raw) {
		return raw, nil
	}
	return buf.Bytes(), nil
}

func decodeMetric(payload []byte) ([]byte, error) {
	if len(payload) == 0 || payload[0] != metricZlibV1 {
		return payload, nil // Legacy JSON and incompressible samples.
	}
	src := bytes.NewReader(payload[1:])
	r, ok := metricReaders.Get().(io.ReadCloser)
	var err error
	if ok {
		err = r.(zlib.Resetter).Reset(src, metricDictionary)
	} else {
		r, err = zlib.NewReaderDict(src, metricDictionary)
	}
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxCompressedMetricInput+1))
	closeErr := r.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(raw) > maxCompressedMetricInput || src.Len() != 0 {
		return nil, fmt.Errorf("invalid market metric frame length")
	}
	metricReaders.Put(r)
	return raw, nil
}
