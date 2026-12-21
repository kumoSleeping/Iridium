package executor

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/cuhost"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
)

type cuStream struct {
	conn  *wire.Conn
	stop  context.CancelFunc
	unsub func()
}

func (e *Executor) cuOn() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cu
}

// CU reports whether Computer Use is currently enabled on this executor.
func (e *Executor) CU() bool { return e.cuOn() }

func (e *Executor) ensureCUHost() *cuhost.Host {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cuh == nil {
		if e.o.CUHost != nil {
			e.cuh = e.o.CUHost
		} else {
			e.cuh = cuhost.New()
		}
	}
	return e.cuh
}

func (e *Executor) cuUsable() bool {
	if !e.cuOn() {
		return false
	}
	return e.ensureCUHost().Usable()
}

func (e *Executor) cuCall(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if !e.cuOn() {
		e.deny(Denial{What: DeniedCU})
		return nil, &wire.Error{Code: wire.CodeDenied, Message: "computer use is turned off on this computer"}
	}
	h := e.ensureCUHost()
	if !h.Usable() {
		return nil, &wire.Error{Code: wire.CodeUnsupported, Message: "native cu is unavailable on this computer"}
	}

	switch method {
	case "cu.run":
		var req api.CURun
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad("%v", err)
		}
		key := sha256.Sum256([]byte(cmp.Or(req.Session, "default")))
		dir := filepath.Join(e.o.State, "cu", fmt.Sprintf("%x", key))
		res, err := h.Run(ctx, key, dir, req)
		if errors.Is(err, cuhost.ErrBusy) {
			return nil, &wire.Error{Code: wire.CodeFailed, Message: err.Error()}
		}
		if err != nil {
			return nil, &wire.Error{Code: wire.CodeBadRequest, Message: err.Error()}
		}
		h.NotifyProducers()
		return res, nil

	case "cu.input":
		var req api.CUInput
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad("%v", err)
		}
		res, err := h.Input(ctx, req)
		if errors.Is(err, cuhost.ErrBusy) {
			return nil, &wire.Error{Code: wire.CodeFailed, Message: err.Error()}
		}
		if err != nil {
			return nil, &wire.Error{Code: wire.CodeBadRequest, Message: err.Error()}
		}
		return res, nil

	case "cu.stream.open":
		var req wire.CUStreamOpen
		if err := json.Unmarshal(params, &req); err != nil || req.Stream == "" {
			return nil, bad("bad cu.stream.open")
		}
		e.mu.Lock()
		conn := e.conn
		if conn == nil {
			e.mu.Unlock()
			return nil, wire.ErrOffline
		}
		if e.cuStreams == nil {
			e.cuStreams = map[string]*cuStream{}
		}
		if prev := e.cuStreams[req.Stream]; prev != nil {
			prev.stop()
			prev.unsub()
			delete(e.cuStreams, req.Stream)
		}
		sctx, cancel := context.WithCancel(context.Background())
		sub, unsub := h.Subscribe("", req.WindowID, req.DisplayID, cuhost.Tier(req.Tier))
		st := &cuStream{conn: conn, stop: cancel, unsub: unsub}
		e.cuStreams[req.Stream] = st
		e.mu.Unlock()

		go func() {
			defer unsub()
			for {
				select {
				case <-sctx.Done():
					return
				case <-sub.Notify():
					for {
						pkt := sub.Take()
						if pkt == nil {
							break
						}
						if err := conn.Notify(sctx, wire.EventCUFrame, wire.CUFrameEvent{
							Stream: req.Stream,
							Wire:   pkt.Wire,
						}); err != nil {
							return
						}
					}
				}
			}
		}()
		return struct{}{}, nil

	case "cu.stream.close":
		var req wire.CUStreamClose
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, bad("%v", err)
		}
		e.mu.Lock()
		if st := e.cuStreams[req.Stream]; st != nil {
			st.stop()
			st.unsub()
			delete(e.cuStreams, req.Stream)
		}
		e.mu.Unlock()
		return struct{}{}, nil
	}
	return nil, &wire.Error{Code: wire.CodeUnsupported, Message: method}
}

func (e *Executor) dropCUStreams(conn *wire.Conn) {
	e.mu.Lock()
	var stop []*cuStream
	for id, st := range e.cuStreams {
		if conn == nil || st.conn == conn {
			stop = append(stop, st)
			delete(e.cuStreams, id)
		}
	}
	cuh := e.cuh
	cuEnabled := e.cu
	e.mu.Unlock()
	for _, st := range stop {
		st.stop()
		st.unsub()
	}
	if cuh != nil && !cuEnabled {
		cuh.Sleep()
	}
}
