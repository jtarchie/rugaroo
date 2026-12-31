package compiler

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"sync/atomic"
)

// OutputMemo is the output cache for a test suite (decision 633): in a directory of its own, without the inference cache under it,
// so every miss is a cold compile; it keeps a program's compile error too, as a suite holds hundreds of programs that must not compile.
// Only the compiles whose context carries it read or write it.
type OutputMemo struct {
	Dir          string
	Hits, Misses atomic.Int64
}

type outputMemoKey struct{}

// WithOutputMemo is ctx for compiles that m may answer.
func WithOutputMemo(ctx context.Context, m *OutputMemo) context.Context {
	return context.WithValue(ctx, outputMemoKey{}, m)
}

func outputMemo(ctx context.Context) *OutputMemo {
	m, _ := ctx.Value(outputMemoKey{}).(*OutputMemo)
	return m
}

// Evict drops the entries used longest ago past maxBytes.
func (m *OutputMemo) Evict(maxBytes int64) { evictLRU(m.Dir, maxBytes, "") }

func (m *OutputMemo) compile(ctx context.Context, preludeFS fs.FS, sources []Source, opts *options, outPath string) ([]byte, error) {
	if outPath != "" {
		outPath = filepath.Join(m.Dir, filepath.Base(outPath))
	}
	if out, ok, err := readOutputCache(ctx, outPath, opts); ok {
		m.Hits.Add(1)
		return out, err
	}
	m.Misses.Add(1)
	out, err := compileCold(ctx, preludeFS, sources, opts)
	var ce compileError
	switch {
	case ctx.Err() != nil: // a cancelled compile answers nothing about the program
	case err == nil:
		storeOutput(outPath, out, nil, true, opts)
	case errors.As(err, &ce) && !errors.Is(err, ErrInternal): // the program's fault, the same next time; any other failure is the machine's or a bug, and runs again
		opts.inputs = opts.disk.seen()
		storeOutput(outPath, nil, err, true, opts)
	}
	return out, err
}

// gzipped is data at the fastest level: generated Go shrinks about eight times, and an entry is written once and read by every later run.
func gzipped(data []byte) []byte {
	var b bytes.Buffer
	w, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed) // the level is a valid one
	_, _ = w.Write(data)                            // a Buffer takes everything
	_ = w.Close()
	return b.Bytes()
}

func gunzip(data []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err //nolint:wrapcheck // only asked whether it is one
	}
	return io.ReadAll(r) //nolint:wrapcheck // as above; the trailing checksum finds a damaged entry
}
