package transport

import (
	"errors"
	"os"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

// Datagramas com outros IDs sao ignorados: no cliente o mesmo socket carrega
// controle e dados, e restos de uma transferencia anterior nao podem vazar.
type IDs struct {
	Session  uint64
	Transfer uint64
}

type Config struct {
	Window     int           // em blocos (-window na CLI)
	RTO        time.Duration // antes da primeira amostra de RTT
	MaxRetries int           // do mesmo bloco, antes de desistir
	Idle       time.Duration // sem nenhum datagrama valido do par
	Linger     time.Duration // receptor segue respondendo FIN repetido (FIN_ACK pode se perder)

	// Roda na goroutine da transferencia: se bloquear, atrasa ACKs e
	// retransmissoes. Tem que ser rapido.
	OnProgress func(Snapshot)
}

var DefaultConfig = Config{
	Window:     32,
	RTO:        time.Second,
	MaxRetries: 10,
	Idle:       30 * time.Second,
	Linger:     time.Second,
}

func (c Config) withDefaults() Config {
	d := DefaultConfig
	if c.Window <= 0 {
		c.Window = d.Window
	}
	if c.RTO <= 0 {
		c.RTO = d.RTO
	}
	if c.MaxRetries <= 0 {
		c.MaxRetries = d.MaxRetries
	}
	if c.Idle <= 0 {
		c.Idle = d.Idle
	}
	if c.Linger < 0 {
		c.Linger = 0
	} else if c.Linger == 0 {
		c.Linger = d.Linger
	}
	return c
}

var ErrTimeout = errors.New("transport: par nao responde")

// Um tick periodico em vez de um timer por bloco: com janelas grandes seriam
// centenas de timers. 10 ms fica bem abaixo do RTO minimo, entao o atraso
// extra na retransmissao e pequeno.
const tickInterval = 10 * time.Millisecond

// O prazo curto de leitura so existe para a leitora notar o sinal de parada.
// Nao da para destravar o ReadFrom de fora mudando o prazo, porque no vconn
// do servidor o novo prazo so vale para a proxima leitura.
const readPoll = 100 * time.Millisecond

type inbound struct {
	h       wire.Header
	payload []byte // so ERROR precisa do payload, e ele e copiado
}

// Leitura em goroutine separada para o laco principal poder esperar ao mesmo
// tempo por datagramas e pelo tick de retransmissao num unico select.
// corrupt nao tem lock: quem chamou so le depois que esta goroutine termina.
func readLoop(conn PacketConn, ids IDs, out chan<- inbound, stop <-chan struct{}, corrupt *uint64) {
	buf := make([]byte, 64*1024)
	for {
		select {
		case <-stop:
			return
		default:
		}
		conn.SetReadDeadline(time.Now().Add(readPoll))
		n, _, err := conn.ReadFrom(buf)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if err != nil {
			return
		}
		h, p, derr := wire.Decode(buf[:n])
		if derr != nil {
			*corrupt++
			continue
		}
		if h.SessionID != ids.Session || h.TransferID != ids.Transfer {
			continue
		}
		var pc []byte
		if h.Type == wire.TypeError {
			pc = append([]byte(nil), p...)
		}
		select {
		case out <- inbound{h: h, payload: pc}:
		case <-stop:
			return
		}
	}
}
