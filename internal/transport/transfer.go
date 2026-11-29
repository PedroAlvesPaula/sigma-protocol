package transport

import (
	"errors"
	"os"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

// IDs identifica uma transferência nos campos Session ID e Transfer ID de
// todos os datagramas. O transporte ignora datagramas com outros IDs (no
// cliente o socket é compartilhado com o controle).
type IDs struct {
	Session  uint64
	Transfer uint64
}

// Config parametriza uma transferência Selective Repeat.
type Config struct {
	Window     int           // janela local em blocos (-window na CLI)
	RTO        time.Duration // RTO inicial (antes da primeira amostra de RTT)
	MaxRetries int           // retransmissões do mesmo bloco antes de desistir
	Idle       time.Duration // tempo máximo sem nenhum datagrama válido do par
	Linger     time.Duration // receptor: tempo respondendo FIN repetido após o FIN_ACK
}

// DefaultConfig são os valores usados quando um campo vem zerado.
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

// ErrTimeout indica que o par parou de responder (nenhum datagrama válido
// dentro de Idle, ou bloco sem ACK após MaxRetries retransmissões).
var ErrTimeout = errors.New("transport: par não responde")

// tickInterval é o período de verificação de prazos vencidos no emissor. Fica
// bem abaixo do RTO mínimo para que a retransmissão seja disparada logo após o
// vencimento, sem criar um timer por bloco.
const tickInterval = 10 * time.Millisecond

// readPoll limita quanto tempo a goroutine leitora bloqueia em cada ReadFrom.
// Datagramas que chegam são entregues na hora; o prazo só serve para a leitora
// reavaliar o sinal de parada periodicamente. Isso funciona em qualquer
// PacketConn, inclusive no vconn do servidor, cujo SetReadDeadline não destrava
// um ReadFrom já em andamento (só vale para a próxima leitura).
const readPoll = 100 * time.Millisecond

// inbound é um datagrama já decodificado e filtrado por IDs, entregue pela
// goroutine leitora ao laço de eventos do emissor.
type inbound struct {
	h       wire.Header
	payload []byte // cópia; só preenchido para ERROR
}

// readLoop lê o socket, decodifica, filtra pelos IDs da transferência e
// entrega os cabeçalhos por out. Datagramas corrompidos são contados em corrupt
// (lido por quem chamou somente após a goroutine terminar, o que o fechamento
// de done garante). Cada ReadFrom usa um prazo curto (readPoll) só para que a
// leitora reavalie stop periodicamente; datagramas que chegam são entregues na
// hora. Termina quando stop é fechado ou o socket dá erro não transitório.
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
