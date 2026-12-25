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

	writeMu    sync.Mutex
	inflightMu sync.Mutex
	inflight   map[uint64]context.CancelFunc
	sem        chan struct{}
}

// NewServer returns a Server reporting version in ping replies.
func NewServer(version string) *Server {
	return &Server{
		version:  version,
		inflight: make(map[uint64]context.CancelFunc),
		sem:      make(chan struct{}, maxInflightRPCs),
	}
}

// Serve reads NDJSON requests from r and writes responses to w until EOF or ctx ends.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	br := bufio.NewReader(r)
	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, err := readNDJSONLine(br)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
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
					s.cancelInflight(cp.ID)
				}
			}
			continue
		}
		select {
		case s.sem <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		rctx, cancel := context.WithCancel(ctx)
		s.inflightMu.Lock()
		s.inflight[req.ID] = cancel
		s.inflightMu.Unlock()

		wg.Go(func() {
			defer func() {
				s.inflightMu.Lock()
				delete(s.inflight, req.ID)
				s.inflightMu.Unlock()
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
			_ = s.writeResponse(w, resp)
		})
	}
}

func (s *Server) cancelInflight(id uint64) {
	s.inflightMu.Lock()
	cancel := s.inflight[id]
	s.inflightMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Server) writeResponse(w io.Writer, resp Response) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = w.Write(b)
	return err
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
