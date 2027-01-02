//go:build linux

package credentialguard

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Native network restrictions may deny even AF_UNIX connect. Use two named
// pipes exclusively for one protected process. The containing directory is
// mounted read-only. No file data is persisted here, and neither end opens
// any path supplied by the peer. HTTP framing reuses the bounded handlers.
const receiptHeader = "X-CC-Request"

var errReceiptUnknown = errors.New("protected command outcome unknown. Check this chat or cron list before retrying")

type pipeConn struct {
	in, out *os.File
	close   func()
}

func pipeAddr() net.Addr               { return &net.UnixAddr{Name: BridgeRoot, Net: "unix"} }
func (*pipeConn) LocalAddr() net.Addr  { return pipeAddr() }
func (*pipeConn) RemoteAddr() net.Addr { return pipeAddr() }

// net/http expects deadline errors on a net.Conn to implement net.Error.
// os.File wraps them in *os.PathError instead. Without this translation an
// idle read generates a stray 400 response, and the server's intentional
// background-read interrupt cancels the connection for the next command.
func (c *pipeConn) Read(b []byte) (int, error) {
	n, err := c.in.Read(b)
	if err != nil && err != io.EOF {
		err = &net.OpError{Op: "read", Net: "unix", Err: err}
	}
	return n, err
}
func (c *pipeConn) Write(b []byte) (int, error) {
	n, err := c.out.Write(b)
	if err != nil {
		err = &net.OpError{Op: "write", Net: "unix", Err: err}
	}
	return n, err
}
func (c *pipeConn) SetReadDeadline(t time.Time) error  { return c.in.SetReadDeadline(t) }
func (c *pipeConn) SetWriteDeadline(t time.Time) error { return c.out.SetWriteDeadline(t) }
func (c *pipeConn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}
func (c *pipeConn) Close() error { c.close(); return nil }

// One HTTP stream serves sequential commands for this agent. Reset its
// parser on timeout or disconnect, only after the old connection closes.
type pipeListener struct {
	in, out *os.File
	ready   chan struct{}
	done    chan struct{}
	close   func()
}

func (*pipeListener) Addr() net.Addr { return pipeAddr() }
func (l *pipeListener) Close() error { l.close(); return nil }
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case <-l.ready:
	}
	release := sync.OnceFunc(func() { l.ready <- struct{}{} })
	conn := &pipeConn{in: l.in, out: l.out, close: release}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		release()
		return nil, net.ErrClosed
	}
	return conn, nil
}

func (p *Process) listen() error {
	return p.listenWithTimeout(2 * time.Minute)
}

func (p *Process) listenWithTimeout(timeout time.Duration) error {
	dir, err := os.MkdirTemp("/tmp", "cc-delivery-")
	if err != nil {
		return ErrUnavailable
	}
	req, res := filepath.Join(dir, "request"), filepath.Join(dir, "response")
	l := &pipeListener{ready: make(chan struct{}, 1), done: make(chan struct{})}
	l.ready <- struct{}{}
	l.close = sync.OnceFunc(func() {
		close(l.done)
		if l.in != nil {
			_ = l.in.Close()
		}
		if l.out != nil {
			_ = l.out.Close()
		}
		_ = os.Remove(req)
		_ = os.Remove(res)
		_ = os.Remove(dir)
	})
	create := func(path string) (*os.File, error) {
		if err := unix.Mkfifo(path, 0600); err != nil {
			return nil, err
		}
		return os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
	}
	if l.in, err = create(req); err == nil {
		l.out, err = create(res)
	}
	if err != nil {
		l.close()
		return ErrUnavailable
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(receiptHeader)
		if len(id) < 16 || len(id) > 96 {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		w.Header().Set(receiptHeader, id)
		p.config.Access.Handler.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: h, ReadHeaderTimeout: timeout, ReadTimeout: timeout, WriteTimeout: timeout, MaxHeaderBytes: 4096, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return p.ctx }}
	p.bridgeDir = dir
	p.closeBridge = sync.OnceFunc(func() { l.close(); _ = srv.Close() })
	go func() { _ = srv.Serve(l) }()
	return nil
}

func dialDelivery(dir string) (net.Conn, error) {
	out, err := os.OpenFile(filepath.Join(dir, "request"), os.O_WRONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	// Separate CLI processes must never interleave requests or replies.
	raw, err := out.SyscallConn()
	if err == nil {
		var lockErr error
		err = raw.Control(func(fd uintptr) { lockErr = unix.Flock(int(fd), unix.LOCK_EX|unix.LOCK_NB) })
		if err == nil {
			err = lockErr
		}
	}
	if err != nil {
		_ = out.Close()
		return nil, err
	}
	in, err := os.OpenFile(filepath.Join(dir, "response"), os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		_ = out.Close()
		return nil, err
	}
	return &pipeConn{in: in, out: out, close: sync.OnceFunc(func() { _ = in.Close(); _ = out.Close() })}, nil
}

type deliveryTransport struct{ dir string }

type deliveryBody struct {
	io.ReadCloser
	conn net.Conn
}

func (b deliveryBody) Close() error {
	err := b.ReadCloser.Close()
	// The HTTP transport can shut down asynchronously. Release the file
	// lock before a second command tries to use the same pair of pipes.
	_ = b.conn.Close()
	return err
}

func (d deliveryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	id := rand.Text()
	r = r.Clone(r.Context())
	r.Header.Set(receiptHeader, id)
	conn, err := dialDelivery(d.dir)
	if err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, err
	}
	t := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil }}
	res, err := t.RoundTrip(r)
	if err != nil {
		_ = conn.Close()
		// A request may already have taken effect before the read failed.
		return nil, fmt.Errorf("%w: %w", errReceiptUnknown, err)
	}
	res.Body = deliveryBody{ReadCloser: res.Body, conn: conn}
	// An interrupted sender might leave a receipt behind. It cannot
	// acknowledge a later command, even within this same conversation.
	if res.Header.Get(receiptHeader) != id {
		_ = res.Body.Close()
		return nil, errReceiptUnknown
	}
	return res, nil
}

func DeliveryClient() *http.Client {
	return &http.Client{Transport: deliveryTransport{dir: BridgeRoot}, Timeout: 3 * time.Minute}
}
