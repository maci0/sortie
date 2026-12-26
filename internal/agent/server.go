package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

const maxInflightRPCs = 32

type nvidiaCache struct {
	mu       sync.Mutex
	bin      string
	nextLook time.Time
	nextRun  time.Time
	last     []GPUStats
}

// Server handles multiplexed NDJSON RPC requests over an io.Reader/io.Writer pair.
type Server struct {
	version string
	daemon  *Daemon

	lastQuery atomic.Int64
	nvidia    nvidiaCache

	cpuMu      sync.Mutex
	hasPrevCPU bool
	prevTotal  uint64
	prevIdle   uint64

	sem chan struct{}
}

type inflightEntry struct {
	cancel context.CancelFunc
}

// NewServer returns a Server reporting version in ping replies.
func NewServer(version string) *Server {
	return &Server{
		version: version,
		sem:     make(chan struct{}, maxInflightRPCs),
	}
}

// Serve reads NDJSON requests from r and writes responses to w until EOF or ctx ends.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	br := bufio.NewReader(r)
	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()

	var (
		wg         sync.WaitGroup
		writeMu    sync.Mutex
		inflightMu sync.Mutex
		inflight   = make(map[uint64]*inflightEntry)
	)
	defer wg.Wait()

	for {
		if ctx.Err() != nil {
			connCancel()
			return ctx.Err()
		}
		line, err := readNDJSONLine(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			connCancel()
			return err
		}
		if len(line) == 0 {
			continue
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		if req.ID == 0 {
			if req.Method == "cancel" {
				var cp CancelParams
				if json.Unmarshal(req.Params, &cp) == nil {
					inflightMu.Lock()
					entry := inflight[cp.ID]
					inflightMu.Unlock()
					if entry != nil {
						entry.cancel()
					}
				}
			}
			continue
		}
		select {
		case s.sem <- struct{}{}:
		case <-ctx.Done():
			connCancel()
			return ctx.Err()
		}
		rctx, cancel := context.WithCancel(connCtx)
		entry := &inflightEntry{cancel: cancel}
		inflightMu.Lock()
		if prev := inflight[req.ID]; prev != nil {
			prev.cancel()
		}
		inflight[req.ID] = entry
		inflightMu.Unlock()

		wg.Go(func() {
			defer func() {
				inflightMu.Lock()
				if inflight[req.ID] == entry {
					delete(inflight, req.ID)
				}
				inflightMu.Unlock()
				cancel()
				<-s.sem
			}()
			res, rerr := s.dispatch(rctx, req.Method, req.Params)
			resp := Response{ID: req.ID}
			if rerr != nil {
				if re, ok := errors.AsType[*RPCError](rerr); ok {
					resp.Error = re
				} else {
					resp.Error = &RPCError{Code: "error", Message: rerr.Error()}
				}
			} else if res != nil {
				raw, merr := json.Marshal(res)
				if merr != nil {
					resp.Error = &RPCError{Code: "marshal", Message: merr.Error()}
				} else {
					resp.Result = raw
				}
			}
			_ = writeResponse(&writeMu, w, resp)
		})
	}
}

func writeResponse(mu *sync.Mutex, w io.Writer, resp Response) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	mu.Lock()
	defer mu.Unlock()
	_, err = w.Write(b)
	return err
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func readNDJSONLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(line)+len(frag) > MaxLineBytes {
			return nil, fmt.Errorf("agent frame exceeds %d bytes", MaxLineBytes)
		}
		if err == nil {
			res := append(line, frag...)
			if len(res) > 0 && res[len(res)-1] == '\n' {
				res = res[:len(res)-1]
			}
			if len(res) > 0 && res[len(res)-1] == '\r' {
				res = res[:len(res)-1]
			}
			return res, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			line = append(line, frag...)
			continue
		}
		return nil, err
	}
}
