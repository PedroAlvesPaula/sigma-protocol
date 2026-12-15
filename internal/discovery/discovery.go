// Package discovery escolhe o servidor da mini-CDN pelo menor RTT mediano,
// medido pelo proprio cliente com PINGs.
//
// Mediana em vez de media para um PONG atrasado nao decidir a escolha. Nao ha
// DNS, anycast nem informacao de carga como numa CDN real; a medicao ativa no
// cliente foi o suficiente para o escopo (ver docs/aplicacao.md).
package discovery

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/auth"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/proto"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/transport"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

type Config struct {
	Count      int           // padrao 5
	Timeout    time.Duration // por rodada, padrao 1s
	MinReplies int           // PONGs para o servidor ser elegivel, padrao 3
}

func (c Config) withDefaults() Config {
	if c.Count <= 0 {
		c.Count = 5
	}
	if c.Timeout <= 0 {
		c.Timeout = time.Second
	}
	if c.MinReplies <= 0 {
		c.MinReplies = min(3, c.Count)
	}
	return c
}

type Result struct {
	Addr   net.Addr
	Sent   int
	RTTs   []time.Duration // ordem de chegada
	Median time.Duration   // 0 se nao houve resposta
	OK     bool            // recebeu pelo menos MinReplies
}

func (r Result) Lost() int { return r.Sent - len(r.RTTs) }

type pending struct {
	server int
	nonce  string
	sent   time.Time
}

// PONG atrasado de rodada anterior ainda conta, porque o RTT e medido a
// partir do envio do proprio PING; descartar puniria servidores distantes.
// Seq unico + nonce + endereco de origem evitam aceitar PONG forjado ou de
// outro servidor.
func Probe(ctx context.Context, conn transport.PacketConn, servers []net.Addr, cfg Config) ([]Result, error) {
	cfg = cfg.withDefaults()
	results := make([]Result, len(servers))
	for i, s := range servers {
		results[i].Addr = s
	}
	defer conn.SetReadDeadline(time.Time{})

	out := make([]byte, wire.MaxDatagram)
	in := make([]byte, 64*1024)
	waiting := map[uint32]pending{}
	var seq uint32

	for range cfg.Count {
		round := map[uint32]bool{}
		for i, s := range servers {
			seq++
			nonce := hex.EncodeToString(auth.NewNonce()[:16])
			payload, _ := proto.Marshal(proto.Ping{Nonce: nonce})
			n, err := wire.Encode(out, wire.Header{Type: wire.TypePing, Seq: seq}, payload)
			if err != nil {
				return nil, err
			}
			waiting[seq] = pending{server: i, nonce: nonce, sent: time.Now()}
			round[seq] = true
			results[i].Sent++
			if _, err := conn.WriteTo(out[:n], s); err != nil {
				// Servidor inalcancavel (ex.: endereco invalido): conta como perda.
				delete(round, seq)
			}
		}

		deadline := time.Now().Add(cfg.Timeout)
		conn.SetReadDeadline(deadline)
		for len(round) > 0 {
			if err := ctx.Err(); err != nil {
				return results, err
			}
			n, addr, err := conn.ReadFrom(in)
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break
			}
			if err != nil {
				// Ex.: ICMP "port unreachable" em UDP conectado; ignora.
				if time.Now().After(deadline) {
					break
				}
				continue
			}
			now := time.Now()
			h, p, err := wire.Decode(in[:n])
			if err != nil || h.Type != wire.TypePong {
				continue
			}
			pd, ok := waiting[h.Ack]
			if !ok || addr == nil || addr.String() != servers[pd.server].String() {
				continue
			}
			var pong proto.Ping
			if proto.Unmarshal(p, &pong) != nil || pong.Nonce != pd.nonce {
				continue
			}
			delete(waiting, h.Ack)
			delete(round, h.Ack)
			results[pd.server].RTTs = append(results[pd.server].RTTs, now.Sub(pd.sent))
		}
	}

	for i := range results {
		results[i].Median = Median(results[i].RTTs)
		results[i].OK = len(results[i].RTTs) >= cfg.MinReplies
	}
	return results, nil
}

var ErrNoServer = errors.New("nenhum servidor disponivel")

// Empate fica com o primeiro da lista, para o resultado ser deterministico.
func Choose(results []Result) (int, error) {
	best := -1
	for i, r := range results {
		if r.OK && (best < 0 || r.Median < results[best].Median) {
			best = i
		}
	}
	if best < 0 {
		return -1, fmt.Errorf("%w: nenhum respondeu a PINGs suficientes", ErrNoServer)
	}
	return best, nil
}

func Median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	m := len(s) / 2
	if len(s)%2 == 1 {
		return s[m]
	}
	return (s[m-1] + s[m]) / 2
}
