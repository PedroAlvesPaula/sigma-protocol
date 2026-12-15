// Package transport e a camada confiavel (Selective Repeat) sobre UDP.
//
// Depende so de uma interface minima de socket para os testes rodarem em
// memoria (Pipe) e com falhas controladas (LossyConn), sem rede de verdade.
package transport

import (
	"net"
	"os"
	"sync"
	"time"
)

type PacketConn interface {
	ReadFrom(p []byte) (n int, addr net.Addr, err error)
	WriteTo(p []byte, addr net.Addr) (int, error)
	SetReadDeadline(t time.Time) error
	LocalAddr() net.Addr
	Close() error
}

var _ PacketConn = (*net.UDPConn)(nil)

// Fila cheia descarta, como o buffer de um socket UDP. Bloquear o escritor
// esconderia problemas de controle de fluxo nos testes.
const DefaultQueueSize = 4096

type datagram struct {
	data []byte
	addr net.Addr
}

type packetQueue struct {
	ch     chan datagram
	closed chan struct{}
	once   sync.Once

	mu         sync.Mutex
	err        error         // devolvido apos o fechamento
	deadline   time.Time     // zero = sem prazo
	deadlineCh chan struct{} // fechado quando o prazo muda, acorda leitores bloqueados
}

func newPacketQueue(size int) *packetQueue {
	if size <= 0 {
		size = DefaultQueueSize
	}
	return &packetQueue{
		ch:         make(chan datagram, size),
		closed:     make(chan struct{}),
		deadlineCh: make(chan struct{}),
	}
}

func (q *packetQueue) push(d datagram) bool {
	select {
	case <-q.closed:
		return false
	default:
	}
	select {
	case q.ch <- d:
		return true
	default:
		return false
	}
}

// Buffer menor que o datagrama trunca, como em UDP.
func (q *packetQueue) read(p []byte) (int, net.Addr, error) {
	for {
		q.mu.Lock()
		deadline, changed := q.deadline, q.deadlineCh
		q.mu.Unlock()

		if q.isClosed() {
			return 0, nil, q.closeErr()
		}

		var timeout <-chan time.Time
		var timer *time.Timer
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			timeout = timer.C
		}

		n, addr, retry, err := q.wait(p, timeout, changed)
		if timer != nil {
			timer.Stop()
		}
		if !retry {
			return n, addr, err
		}
		// Prazo mudou durante a espera: recomeca com o novo valor.
	}
}

func (q *packetQueue) wait(p []byte, timeout <-chan time.Time, changed <-chan struct{}) (n int, addr net.Addr, retry bool, err error) {
	select {
	case d := <-q.ch:
		return copy(p, d.data), d.addr, false, nil
	case <-q.closed:
		return 0, nil, false, q.closeErr()
	case <-timeout:
		return 0, nil, false, os.ErrDeadlineExceeded
	case <-changed:
		return 0, nil, true, nil
	}
}

func (q *packetQueue) setDeadline(t time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.deadline = t
	close(q.deadlineCh)
	q.deadlineCh = make(chan struct{})
}

func (q *packetQueue) close(err error) {
	q.once.Do(func() {
		q.mu.Lock()
		q.err = err
		q.mu.Unlock()
		close(q.closed)
	})
}

func (q *packetQueue) closeErr() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.err
}

func (q *packetQueue) isClosed() bool {
	select {
	case <-q.closed:
		return true
	default:
		return false
	}
}

type MemAddr string

func (a MemAddr) Network() string { return "mem" }
func (a MemAddr) String() string  { return string(a) }

type memConn struct {
	local MemAddr
	in    *packetQueue
	peer  *memConn
}

// Canal perfeito (sem perda, em ordem); as falhas vem de LossyConn por cima.
func Pipe(queueSize int) (a, b PacketConn) {
	ca := &memConn{local: "mem-a", in: newPacketQueue(queueSize)}
	cb := &memConn{local: "mem-b", in: newPacketQueue(queueSize)}
	ca.peer, cb.peer = cb, ca
	return ca, cb
}

func (c *memConn) ReadFrom(p []byte) (int, net.Addr, error) { return c.in.read(p) }

func (c *memConn) WriteTo(p []byte, _ net.Addr) (int, error) {
	if c.in.isClosed() {
		return 0, net.ErrClosed
	}
	// Descarta em silencio se o outro lado estiver cheio ou fechado, como UDP.
	c.peer.in.push(datagram{data: append([]byte(nil), p...), addr: c.local})
	return len(p), nil
}

func (c *memConn) SetReadDeadline(t time.Time) error {
	c.in.setDeadline(t)
	return nil
}

func (c *memConn) LocalAddr() net.Addr { return c.local }

func (c *memConn) Close() error {
	c.in.close(net.ErrClosed)
	return nil
}
