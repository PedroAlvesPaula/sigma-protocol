package server

import (
	"net"
	"os"
	"sync"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/transport"
)

// O servidor usa um socket UDP so para todos os clientes, e o laco principal
// distribui os datagramas por transferencia. vconn faz cada transferencia
// enxergar um socket exclusivo, assim o transporte e o mesmo no cliente, no
// servidor e nos testes, sem saber que existe multiplexacao.
type vconn struct {
	sock transport.PacketConn
	peer net.Addr
	ch   chan []byte

	closeOnce sync.Once
	closed    chan struct{}

	mu       sync.Mutex
	deadline time.Time
}

var _ transport.PacketConn = (*vconn)(nil)

// Fila cheia descarta, como um socket: o transporte recupera por
// retransmissao, e o laco principal nunca trava por causa de um cliente lento.
const vconnQueue = 4096

func newVConn(sock transport.PacketConn, peer net.Addr) *vconn {
	return &vconn{sock: sock, peer: peer, ch: make(chan []byte, vconnQueue), closed: make(chan struct{})}
}

func (v *vconn) push(b []byte) {
	select {
	case v.ch <- b:
	default:
	}
}

func (v *vconn) ReadFrom(p []byte) (int, net.Addr, error) {
	v.mu.Lock()
	deadline := v.deadline
	v.mu.Unlock()

	var timeout <-chan time.Time
	if !deadline.IsZero() {
		wait := time.Until(deadline)
		if wait <= 0 {
			return 0, nil, os.ErrDeadlineExceeded
		}
		t := time.NewTimer(wait)
		defer t.Stop()
		timeout = t.C
	}
	select {
	case b := <-v.ch:
		return copy(p, b), v.peer, nil
	case <-v.closed:
		return 0, nil, net.ErrClosed
	case <-timeout:
		return 0, nil, os.ErrDeadlineExceeded
	}
}

func (v *vconn) WriteTo(p []byte, _ net.Addr) (int, error) {
	select {
	case <-v.closed:
		return 0, net.ErrClosed
	default:
	}
	return v.sock.WriteTo(p, v.peer)
}

// So vale para a proxima leitura, nao acorda um ReadFrom ja bloqueado. Basta
// porque o transporte sempre define o prazo antes de ler.
func (v *vconn) SetReadDeadline(t time.Time) error {
	v.mu.Lock()
	v.deadline = t
	v.mu.Unlock()
	return nil
}

func (v *vconn) LocalAddr() net.Addr { return v.sock.LocalAddr() }

func (v *vconn) Close() error {
	v.closeOnce.Do(func() { close(v.closed) })
	return nil
}
