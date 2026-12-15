// Package control e o pedido/resposta confiavel das mensagens de controle.
//
// Stop-and-wait basta aqui: o controle e uma mensagem por vez e pequena, nao
// compensa reaproveitar o Selective Repeat. A requisicao leva um numero em
// Seq e a resposta o ecoa em Ack. O servidor guarda a ultima resposta de cada
// sessao e a reenvia se a mesma requisicao chegar de novo, entao retransmitir
// e seguro mesmo para PUT/GET, que nao sao idempotentes por natureza.
package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/proto"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/transport"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

type Config struct {
	// Dobra a cada tentativa ate MaxTimeout.
	Timeout    time.Duration
	MaxTimeout time.Duration
	Attempts   int
}

// Cobre RTT de ate ~1s (o cenario 4 tem 400 ms) e desiste em cerca de 15s.
var DefaultConfig = Config{Timeout: 500 * time.Millisecond, MaxTimeout: 4 * time.Second, Attempts: 6}

func (c Config) withDefaults() Config {
	if c.Timeout <= 0 {
		c.Timeout = DefaultConfig.Timeout
	}
	if c.MaxTimeout < c.Timeout {
		c.MaxTimeout = max(DefaultConfig.MaxTimeout, c.Timeout)
	}
	if c.Attempts <= 0 {
		c.Attempts = DefaultConfig.Attempts
	}
	return c
}

var ErrNoResponse = errors.New("servidor nao responde")

func Send(conn transport.PacketConn, peer net.Addr, h wire.Header, payload []byte) error {
	buf := make([]byte, wire.MaxDatagram)
	n, err := wire.Encode(buf, h, payload)
	if err != nil {
		return err
	}
	_, err = conn.WriteTo(buf[:n], peer)
	return err
}

// Datagramas que nao casam (tipo, Ack ou sessao) sao descartados em silencio:
// podem ser respostas atrasadas de uma tentativa anterior.
func Call(ctx context.Context, conn transport.PacketConn, peer net.Addr, h wire.Header,
	payload []byte, cfg Config, want ...wire.MsgType) (wire.Header, []byte, error) {

	cfg = cfg.withDefaults()
	out := make([]byte, wire.MaxDatagram)
	n, err := wire.Encode(out, h, payload)
	if err != nil {
		return wire.Header{}, nil, err
	}
	defer conn.SetReadDeadline(time.Time{})

	buf := make([]byte, 64*1024)
	timeout := cfg.Timeout
	for attempt := 1; attempt <= cfg.Attempts; attempt++ {
		if _, err := conn.WriteTo(out[:n], peer); err != nil {
			return wire.Header{}, nil, fmt.Errorf("enviando %v: %w", h.Type, err)
		}
		deadline := time.Now().Add(timeout)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		conn.SetReadDeadline(deadline)
		for {
			if err := ctx.Err(); err != nil {
				return wire.Header{}, nil, err
			}
			m, addr, err := conn.ReadFrom(buf)
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break // proxima tentativa
			}
			if err != nil {
				return wire.Header{}, nil, err
			}
			if peer != nil && addr != nil && addr.String() != peer.String() {
				continue
			}
			rh, rp, err := wire.Decode(buf[:m])
			if err != nil || rh.Ack != h.Seq {
				continue
			}
			if h.SessionID != 0 && rh.SessionID != h.SessionID {
				continue
			}
			if rh.Type == wire.TypeError {
				return rh, nil, proto.ParseError(rp)
			}
			if slices.Contains(want, rh.Type) {
				return rh, slices.Clone(rp), nil
			}
		}
		if err := ctx.Err(); err != nil {
			return wire.Header{}, nil, err
		}
		timeout = min(2*timeout, cfg.MaxTimeout)
	}
	return wire.Header{}, nil, fmt.Errorf("%w: %v sem resposta apos %d tentativas", ErrNoResponse, h.Type, cfg.Attempts)
}
