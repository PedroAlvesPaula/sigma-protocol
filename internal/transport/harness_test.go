package transport

import (
	"context"
	"math/rand/v2"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

const blockSize = files.BlockSize

// makeData gera n bytes determinísticos (semente derivada de n).
func makeData(n int) []byte {
	rng := rand.New(rand.NewPCG(uint64(n), 42))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	return b
}

// readerAt adapta um []byte a io.ReaderAt (bytes.Reader também serviria; este é
// explícito para os testes).
type readerAt []byte

func (r readerAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(r)) {
		return 0, nil
	}
	n := copy(p, r[off:])
	return n, nil
}

// writerTo acumula o que o receptor grava, em ordem.
type writerTo struct {
	mu  sync.Mutex
	buf []byte
}

func (w *writerTo) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	return len(p), nil
}

func (w *writerTo) bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buf...)
}

// result reúne o desfecho de uma transferência completa.
type result struct {
	send, recv         Stats
	sendErr, recvErr   error
	received           []byte
}

// runXfer roda Send e Receive ligados por um Pipe, opcionalmente envolvendo
// cada ponta com wrapS/wrapR (perda, atraso, instrumentação).
func runXfer(t *testing.T, data []byte, scfg, rcfg Config,
	wrapS, wrapR func(PacketConn) PacketConn) result {
	t.Helper()
	a, b := Pipe(0)
	var sconn, rconn PacketConn = a, b
	if wrapS != nil {
		sconn = wrapS(a)
	}
	if wrapR != nil {
		rconn = wrapR(b)
	}
	ids := IDs{Session: 1, Transfer: 1}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var dst writerTo
	var res result
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		res.recv, res.recvErr = Receive(ctx, rconn, a.LocalAddr(), ids, &dst,
			int64(len(data)), rcfg, func() error { return nil })
	}()
	res.send, res.sendErr = Send(ctx, sconn, b.LocalAddr(), ids,
		readerAt(data), int64(len(data)), scfg)
	wg.Wait()
	res.received = dst.bytes()
	return res
}

// tapConn instrumenta uma ponta: conta DATA/ACK enviados por seq e pode
// descartar um número determinado de vezes um seq específico.
type tapConn struct {
	PacketConn
	mu       sync.Mutex
	dropData map[uint32]int
	dropAck  map[uint32]int
	sentData map[uint32]int
	sentAck  map[uint32]int
}

func newTap(c PacketConn) *tapConn {
	return &tapConn{
		PacketConn: c,
		dropData:   map[uint32]int{}, dropAck: map[uint32]int{},
		sentData: map[uint32]int{}, sentAck: map[uint32]int{},
	}
}

func (c *tapConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if h, _, err := wire.Decode(p); err == nil {
		c.mu.Lock()
		switch h.Type {
		case wire.TypeData:
			c.sentData[h.Seq]++
			if c.dropData[h.Seq] > 0 {
				c.dropData[h.Seq]--
				c.mu.Unlock()
				return len(p), nil // descarta silenciosamente, como UDP
			}
		case wire.TypeAck:
			c.sentAck[h.Ack]++
			if c.dropAck[h.Ack] > 0 {
				c.dropAck[h.Ack]--
				c.mu.Unlock()
				return len(p), nil
			}
		}
		c.mu.Unlock()
	}
	return c.PacketConn.WriteTo(p, addr)
}

func (c *tapConn) dataSends(seq uint32) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sentData[seq]
}

// delayed envolve uma ponta com atraso fixo por datagrama (simula metade do RTT).
func delayed(inner PacketConn, d time.Duration) PacketConn {
	c, err := NewLossyConn(inner, LossyConfig{Send: Impairment{Delay: d}})
	if err != nil {
		panic(err)
	}
	return c
}
