package relaypeer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

var httpProxy = http.ProxyFromEnvironment

type frame struct {
	ID        string          `json:"id"`
	Operation string          `json:"op,omitempty"`
	Reply     bool            `json:"reply,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Error     string          `json:"error,omitempty"`
}
type Connection struct {
	Node    string
	epoch   uint64
	service *Service
	ws      *websocket.Conn
	mu      sync.Mutex
	pending map[string]chan frame
	control chan frame
	data    chan frame
	done    chan struct{}
	once    sync.Once
}

func (c *Connection) close() { c.once.Do(func() { close(c.done); _ = c.ws.Close() }) }
func (c *Connection) enqueue(ctx context.Context, f frame) error {
	q := c.control
	if f.Operation == "handoff_chunk" || f.Operation == "file_chunk" || f.Operation == "file_read" || f.Operation == "share_read" || f.Operation == "share_lines" || f.Operation == "share_grep" || f.Operation == "share_search" || f.Operation == "result_text" {
		q = c.data
	}
	select {
	case q <- f:
		return nil
	case <-c.done:
		return ErrDisconnected
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *Connection) Call(ctx context.Context, op string, input, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if len(data) > MaxFrame-2048 {
		return errors.New("relay: request frame too large")
	}
	id := randomID()
	ch := make(chan frame, 1)
	c.mu.Lock()
	if len(c.pending) >= 32 {
		c.mu.Unlock()
		return ErrCallLimit
	}
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	if err = c.enqueue(ctx, frame{ID: id, Operation: op, Data: data}); err != nil {
		return err
	}
	select {
	case reply := <-ch:
		if reply.Error != "" {
			return errors.New(reply.Error)
		}
		if out != nil {
			return json.Unmarshal(reply.Data, out)
		}
		return nil
	case <-c.done:
		return fmt.Errorf("%w; query the original task ID", ErrDisconnected)
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) attach(ws *websocket.Conn, node, generation string) *Connection {
	c := &Connection{Node: node, service: s, ws: ws, pending: map[string]chan frame{}, control: make(chan frame, 64), data: make(chan frame, 8), done: make(chan struct{})}
	s.mu.Lock()
	peer, paired := s.state.Peers[node]
	if s.ctx.Err() != nil || !paired || peer.Paused || peer.Generation != generation {
		s.mu.Unlock()
		c.close()
		return c
	}
	s.wg.Add(2)
	if old := s.conns[node]; old != nil {
		old.close()
	}
	s.epoch++
	c.epoch = s.epoch
	s.conns[node] = c
	s.mu.Unlock()
	ws.SetReadLimit(MaxFrame)
	_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
	ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(60 * time.Second)) })
	go func() { defer s.wg.Done(); c.writeLoop() }()
	go func() {
		defer s.wg.Done()
		defer c.close()
		defer func() {
			s.mu.Lock()
			if s.conns[node] == c {
				delete(s.conns, node)
			}
			s.mu.Unlock()
		}()
		c.readLoop()
	}()
	if s.OnConnected != nil {
		s.OnConnected(node)
	}
	return c
}
func (c *Connection) writeLoop() {
	defer c.close()
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-c.service.ctx.Done():
			return
		default:
		}
		select {
		case <-tick.C:
			if c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
		default:
		}
		var f frame
		select {
		case f = <-c.control:
		default:
			select {
			case f = <-c.control:
			case f = <-c.data:
			case <-tick.C:
				if err := c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
					return
				}
				continue
			case <-c.done:
				return
			case <-c.service.ctx.Done():
				return
			}
		}
		_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := c.ws.WriteJSON(f); err != nil {
			return
		}
	}
}
func (c *Connection) readLoop() {
	for {
		select {
		case <-c.done:
			return
		case <-c.service.ctx.Done():
			return
		default:
		}
		var f frame
		if err := c.ws.ReadJSON(&f); err != nil {
			return
		}
		if len(f.ID) != 48 {
			return
		}
		_ = c.ws.SetReadDeadline(time.Now().Add(60 * time.Second))
		if f.Reply {
			c.mu.Lock()
			ch := c.pending[f.ID]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- f:
				default:
				}
			}
			continue
		}
		slots := c.service.rpcSlots
		switch f.Operation {
		case "handoff_begin", "handoff_chunk", "handoff_commit", "handoff_abort", "file_begin", "file_chunk", "file_seal", "file_abort", "file_read", "share_list", "share_stat", "share_open", "share_read", "share_info", "share_lines", "share_grep", "share_search", "share_manifest", "share_manifest_get", "share_discover", "share_capabilities", "result_text":
			slots = c.service.fileSlots
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = c.enqueue(c.service.ctx, frame{ID: f.ID, Reply: true, Error: "relay: request capacity reached"})
			continue
		}
		c.service.wg.Add(1)
		go func(f frame) {
			defer c.service.wg.Done()
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(c.service.ctx, 12*time.Second)
			defer cancel()
			var value any
			var err error
			if !c.service.Current(c) {
				err = errors.New("relay: stale connection")
			} else if f.Operation == "ping" {
				value = "pong"
			} else {
				value, err = c.service.handler(ctx, c, f.Operation, f.Data)
			}
			reply := frame{ID: f.ID, Operation: f.Operation, Reply: true}
			if err != nil {
				reply.Error = err.Error()
			} else {
				reply.Data, err = json.Marshal(value)
				if err != nil || len(reply.Data) > MaxFrame-2048 {
					reply.Data = nil
					reply.Error = "relay: response too large"
				}
			}
			_ = c.enqueue(ctx, reply)
		}(f)
	}
}
func (s *Service) StartDial(node string) {
	s.mu.Lock()
	if s.dialing == nil {
		s.dialing = map[string]bool{}
	}
	if s.ctx.Err() != nil || s.dialing[node] {
		s.mu.Unlock()
		return
	}
	s.dialing[node] = true
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.dialing, node)
			peer, ok := s.state.Peers[node]
			restart := s.ctx.Err() == nil && ok && peer.Dial && !peer.Paused && s.conns[node] == nil
			s.mu.Unlock()
			if restart {
				s.StartDial(node)
			}
		}()
		backoff := time.Second
		for {
			select {
			case <-s.ctx.Done():
				return
			default:
			}
			p, ok := s.Peer(node)
			if !ok || !p.Dial || p.Paused {
				return
			}
			s.mu.Lock()
			existing := s.conns[node]
			s.mu.Unlock()
			if existing != nil {
				select {
				case <-existing.done:
				case <-s.ctx.Done():
					return
				}
			}
			p, ok = s.Peer(node)
			if !ok || !p.Dial || p.Paused {
				return
			}
			ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
			ws, result, err := s.clientHandshake(ctx, p.URL, node, authentication{Mode: "connect"}, "")
			cancel()
			if err == nil && result.PairGeneration != "" && result.PairGeneration != p.Generation {
				_ = ws.Close()
				err = errors.New("relay: pairing generation changed")
			}
			if err == nil {
				backoff = time.Second
				c := s.attach(ws, node, p.Generation)
				select {
				case <-c.done:
				case <-s.ctx.Done():
					return
				}
			}
			timer := time.NewTimer(backoff)
			select {
			case <-timer.C:
			case <-s.ctx.Done():
				timer.Stop()
				return
			}
			backoff = min(backoff*2, 30*time.Second)
		}
	}()
}
