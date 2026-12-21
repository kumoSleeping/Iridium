package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/kumoSleeping/iridium/internal/api"
	"github.com/kumoSleeping/iridium/internal/remote/wire"
)

// RunCU executes an ICU script on a connected executor advertising wire.CapCU.
func (m *Machine) RunCU(ctx context.Context, req api.CURun) (api.CUResult, error) {
	if !m.Has(wire.CapCU) {
		return api.CUResult{}, &wire.Error{Code: wire.CodeUnsupported, Message: "computer does not have Computer Use enabled"}
	}
	c, err := m.Conn()
	if err != nil {
		return api.CUResult{}, err
	}
	var out api.CUResult
	if err := c.Call(ctx, "cu.run", req, &out); err != nil {
		return api.CUResult{}, err
	}
	return out, nil
}

// InputCU executes one low-latency interactive input or clipboard action on an executor advertising wire.CapCU.
func (m *Machine) InputCU(ctx context.Context, req api.CUInput) (api.CUInputResult, error) {
	if !m.Has(wire.CapCU) {
		return api.CUInputResult{}, &wire.Error{Code: wire.CodeUnsupported, Message: "computer does not have Computer Use enabled"}
	}
	c, err := m.Conn()
	if err != nil {
		return api.CUInputResult{}, err
	}
	var out api.CUInputResult
	if err := c.Call(ctx, "cu.input", req, &out); err != nil {
		return api.CUInputResult{}, err
	}
	return out, nil
}

// StreamCU subscribes to a dirty-tile live preview stream on an executor advertising wire.CapCU.
func (m *Machine) StreamCU(ctx context.Context, windowID, displayID uint32, tier string, writePacket func([]byte) error) error {
	if !m.Has(wire.CapCU) {
		return &wire.Error{Code: wire.CodeUnsupported, Message: "computer does not have Computer Use enabled"}
	}
	c, err := m.Conn()
	if err != nil {
		return err
	}
	var rawID [12]byte
	_, _ = rand.Read(rawID[:])
	streamID := "cus_" + hex.EncodeToString(rawID[:])

	frames := make(chan []byte, 4)
	m.mu.Lock()
	if m.cuSinks == nil {
		m.cuSinks = map[string]chan []byte{}
	}
	m.cuSinks[streamID] = frames
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.cuSinks, streamID)
		m.mu.Unlock()
		cctx, cancel := context.WithTimeout(context.Background(), 2_000_000_000)
		defer cancel()
		_ = c.Call(cctx, "cu.stream.close", wire.CUStreamClose{Stream: streamID}, nil)
	}()

	if err := c.Call(ctx, "cu.stream.open", wire.CUStreamOpen{
		Stream:    streamID,
		WindowID:  windowID,
		DisplayID: displayID,
		Tier:      tier,
	}, nil); err != nil {
		return err
	}

	m.mu.Lock()
	gone := m.change
	cur := m.conn
	m.mu.Unlock()
	if cur != c {
		return wire.ErrOffline
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-gone:
			return fmt.Errorf("executor disconnected")
		case pkt := <-frames:
			if err := writePacket(pkt); err != nil {
				return err
			}
		}
	}
}

func (m *Machine) onCUFrame(params json.RawMessage) {
	var ev wire.CUFrameEvent
	if json.Unmarshal(params, &ev) != nil || ev.Stream == "" || len(ev.Wire) == 0 {
		return
	}
	m.mu.Lock()
	ch := m.cuSinks[ev.Stream]
	m.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- ev.Wire:
	default:
	}
}
