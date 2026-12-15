package transport

import (
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"sync"
	"time"
)

// Probabilidades em [0, 1], sorteadas de forma independente por datagrama.
type Impairment struct {
	Loss      float64
	Duplicate float64 // entrega uma copia extra
	Corrupt   float64 // altera um byte de cada copia
	Delay     time.Duration
	Jitter    time.Duration // extra uniforme em [0, Jitter); e o que gera reordenacao
}

func (im Impairment) validate(dir string) error {
	probs := []struct {
		name string
		p    float64
	}{{"Loss", im.Loss}, {"Duplicate", im.Duplicate}, {"Corrupt", im.Corrupt}}
	for _, pr := range probs {
		if math.IsNaN(pr.p) || pr.p < 0 || pr.p > 1 {
			return fmt.Errorf("transport: %s.%s = %v fora de [0, 1]", dir, pr.name, pr.p)
		}
	}
	if im.Delay < 0 || im.Jitter < 0 {
		return fmt.Errorf("transport: %s: Delay e Jitter nao podem ser negativos", dir)
	}
	return nil
}

type LossyConfig struct {
	// Um gerador por direcao: assim o volume de ACKs nao muda os sorteios
	// aplicados aos DATA, e o mesmo experimento se repete igual.
	Seed      uint64
	Send      Impairment
	Recv      Impairment
	QueueSize int
}

type DirectionStats struct {
	Packets    uint64
	Dropped    uint64
	Duplicated uint64
	Corrupted  uint64
	Overflow   uint64 // fila de recepcao cheia (so Recv)
}

type LossyStats struct {
	Send, Recv DirectionStats
}

// Simulador de falhas usado nos testes e nos experimentos sem netem.
//
// Cada datagrama atrasado tem seu proprio time.AfterFunc em vez de uma fila
// com sleep: dormir no WriteTo limitaria a vazao do emissor e mediria o
// simulador, nao o protocolo.
//
// A conexao interna e lida por uma goroutine propria, e SetReadDeadline atua
// sobre a fila do LossyConn; assim a perda na recepcao funciona sobre
// qualquer PacketConn.
type LossyConn struct {
	inner PacketConn
	send  *impairer
	recv  *impairer
	queue *packetQueue

	closeOnce sync.Once
	closed    chan struct{}
	readDone  chan struct{}
}

var _ PacketConn = (*LossyConn)(nil)

// inner passa a ser do LossyConn; ler dele por fora rouba datagramas.
func NewLossyConn(inner PacketConn, cfg LossyConfig) (*LossyConn, error) {
	if err := cfg.Send.validate("Send"); err != nil {
		return nil, err
	}
	if err := cfg.Recv.validate("Recv"); err != nil {
		return nil, err
	}
	c := &LossyConn{
		inner: inner,
		// Constantes distintas separam os fluxos aleatorios das direcoes.
		send:     newImpairer(cfg.Send, cfg.Seed, 0x53454e44), // "SEND"
		recv:     newImpairer(cfg.Recv, cfg.Seed, 0x52454356), // "RECV"
		queue:    newPacketQueue(cfg.QueueSize),
		closed:   make(chan struct{}),
		readDone: make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *LossyConn) readLoop() {
	defer close(c.readDone)
	buf := make([]byte, 64*1024)
	for {
		n, addr, err := c.inner.ReadFrom(buf)
		if err != nil {
			if c.isClosed() {
				c.queue.close(net.ErrClosed)
			} else {
				c.queue.close(err)
			}
			return
		}
		c.recv.apply(buf[:n], c.closed, func(b []byte) error {
			if !c.queue.push(datagram{data: b, addr: addr}) {
				c.recv.countOverflow()
			}
			return nil
		})
	}
}

func (c *LossyConn) ReadFrom(p []byte) (int, net.Addr, error) {
	return c.queue.read(p)
}

// Como em UDP, descarte ou atraso nao viram erro para quem escreve.
func (c *LossyConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if c.isClosed() {
		return 0, net.ErrClosed
	}
	err := c.send.apply(p, c.closed, func(b []byte) error {
		_, err := c.inner.WriteTo(b, addr)
		return err
	})
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *LossyConn) SetReadDeadline(t time.Time) error {
	c.queue.setDeadline(t)
	return nil
}

func (c *LossyConn) LocalAddr() net.Addr { return c.inner.LocalAddr() }

func (c *LossyConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.closed)
		c.queue.close(net.ErrClosed)
		err = c.inner.Close()
		<-c.readDone
	})
	return err
}

func (c *LossyConn) Stats() LossyStats {
	return LossyStats{Send: c.send.snapshot(), Recv: c.recv.snapshot()}
}

func (c *LossyConn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

type impairer struct {
	cfg Impairment

	mu    sync.Mutex
	rng   *rand.Rand
	stats DirectionStats
}

func newImpairer(cfg Impairment, seed, stream uint64) *impairer {
	return &impairer{cfg: cfg, rng: rand.New(rand.NewPCG(seed, stream))}
}

type delivery struct {
	data  []byte
	delay time.Duration
}

// Sorteia tudo antes de entregar qualquer copia, para a sequencia de
// numeros aleatorios nao depender do tempo de entrega.
func (im *impairer) plan(p []byte) []delivery {
	im.mu.Lock()
	defer im.mu.Unlock()

	im.stats.Packets++
	if im.cfg.Loss > 0 && im.rng.Float64() < im.cfg.Loss {
		im.stats.Dropped++
		return nil
	}
	copies := 1
	if im.cfg.Duplicate > 0 && im.rng.Float64() < im.cfg.Duplicate {
		im.stats.Duplicated++
		copies = 2
	}
	out := make([]delivery, copies)
	for i := range out {
		b := append([]byte(nil), p...)
		if im.cfg.Corrupt > 0 && len(b) > 0 && im.rng.Float64() < im.cfg.Corrupt {
			im.stats.Corrupted++
			// XOR com valor nao nulo: o byte sempre muda.
			b[im.rng.IntN(len(b))] ^= byte(1 + im.rng.IntN(255))
		}
		d := im.cfg.Delay
		if im.cfg.Jitter > 0 {
			d += time.Duration(im.rng.Int64N(int64(im.cfg.Jitter)))
		}
		out[i] = delivery{data: b, delay: d}
	}
	return out
}

func (im *impairer) apply(p []byte, closed <-chan struct{}, deliver func([]byte) error) error {
	var first error
	for _, d := range im.plan(p) {
		if d.delay == 0 {
			if err := deliver(d.data); err != nil && first == nil {
				first = err
			}
			continue
		}
		data := d.data
		time.AfterFunc(d.delay, func() {
			select {
			case <-closed:
			default:
				_ = deliver(data)
			}
		})
	}
	return first
}

func (im *impairer) countOverflow() {
	im.mu.Lock()
	im.stats.Overflow++
	im.mu.Unlock()
}

func (im *impairer) snapshot() DirectionStats {
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.stats
}
