// Package server e o servidor Sigma (detalhes em docs/aplicacao.md).
//
// Um socket UDP so, lido por uma goroutine (Serve), porque UDP nao tem
// accept: todos os clientes chegam pela mesma porta. Datagramas de
// transferencia vao para a fila da vconn correspondente; PING e controle sao
// respondidos ali mesmo. Os handlers de controle nunca esperam a rede, entao
// atende-los no laco principal nao segura os outros clientes. Cada
// transferencia roda em goroutine propria.
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/auth"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/transport"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/xfer"
)

type Config struct {
	Catalog  *files.Catalog // obrigatorio
	Password string         // obrigatoria
	Xfer     xfer.Config

	SessionIdle  time.Duration // padrao 2 min
	MaxSessions  int           // padrao 64
	MaxTransfers int           // padrao 16
	Logger       *slog.Logger  // padrao slog.Default()

	// Funcao em vez de *dashboard.Dashboard para o servidor nao depender do
	// pacote do dashboard.
	Progress func(name string, transfer uint64) func(transport.Snapshot)
}

type Server struct {
	cfg  Config
	conn transport.PacketConn
	key  [sha256.Size]byte
	log  *slog.Logger

	mu        sync.Mutex
	sessions  map[uint64]*session
	transfers map[xferKey]*transfer
	finished  map[xferKey]finished

	wg sync.WaitGroup
}

type xferKey struct{ session, transfer uint64 }

type transfer struct {
	vc   *vconn
	addr string
}

type finished struct {
	reply   []byte
	expires time.Time
}

func New(conn transport.PacketConn, cfg Config) (*Server, error) {
	if cfg.Catalog == nil {
		return nil, errors.New("server: Catalog obrigatorio")
	}
	if cfg.Password == "" {
		return nil, errors.New("server: senha obrigatoria")
	}
	if cfg.SessionIdle <= 0 {
		cfg.SessionIdle = 2 * time.Minute
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 64
	}
	if cfg.MaxTransfers <= 0 {
		cfg.MaxTransfers = 16
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Server{
		cfg: cfg, conn: conn, key: auth.Key(cfg.Password), log: cfg.Logger,
		sessions:  map[uint64]*session{},
		transfers: map[xferKey]*transfer{},
		finished:  map[xferKey]finished{},
	}, nil
}

// Calcula os hashes na partida: o GET e atendido no laco principal, e ler um
// arquivo de 80 MB ali travaria todos os clientes. O log serve de "hash
// original" no relatorio.
func (s *Server) WarmHashes() error {
	entries, err := s.cfg.Catalog.List()
	if err != nil {
		return err
	}
	for _, e := range entries {
		sum, err := s.cfg.Catalog.Hash(e.Name)
		if err != nil {
			return fmt.Errorf("hash de %q: %w", e.Name, err)
		}
		s.log.Info("arquivo disponivel", "nome", e.Name, "bytes", e.Size, "sha256", hex.EncodeToString(sum[:]))
	}
	return nil
}

func (s *Server) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		s.wg.Wait()
	}()

	buf := make([]byte, 64*1024)
	lastSweep := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		// Prazo curto para checar ctx e limpar sessoes periodicamente.
		s.conn.SetReadDeadline(time.Now().Add(time.Second))
		n, addr, err := s.conn.ReadFrom(buf)
		if time.Since(lastSweep) > time.Second {
			s.sweep(time.Now())
			lastSweep = time.Now()
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		s.handle(ctx, buf[:n], addr)
	}
}

// dg e reutilizado depois do retorno; quem guardar precisa copiar.
func (s *Server) handle(ctx context.Context, dg []byte, addr net.Addr) {
	h, p, err := wire.Decode(dg)
	if err != nil {
		s.log.Debug("datagrama descartado", "de", addr, "erro", err)
		return
	}
	switch h.Type {
	case wire.TypeData, wire.TypeAck, wire.TypeFin, wire.TypeFinAck, wire.TypeError:
		s.route(h, dg, addr)
	case wire.TypePing:
		s.reply(addr, wire.Header{Type: wire.TypePong, Ack: h.Seq}, p)
	case wire.TypeHello:
		s.handleHello(h, addr)
	case wire.TypeAuth, wire.TypeList, wire.TypeGet, wire.TypePut:
		s.handleRequest(ctx, h, p, addr)
	default:
		// Tipos que so o servidor envia (CHALLENGE, META, ...): ignorados.
	}
}

func (s *Server) route(h wire.Header, dg []byte, addr net.Addr) {
	key := xferKey{h.SessionID, h.TransferID}
	s.mu.Lock()
	t, ok := s.transfers[key]
	fin, done := s.finished[key]
	if sess := s.sessions[h.SessionID]; sess != nil && sess.addr == addr.String() {
		sess.lastSeen = time.Now()
	}
	s.mu.Unlock()

	switch {
	case ok && t.addr == addr.String():
		t.vc.push(append([]byte(nil), dg...))
	case done && h.Type == wire.TypeFin:
		s.conn.WriteTo(fin.reply, addr) // FIN repetido apos o fim: reconfirma
	}
}

func (s *Server) reply(addr net.Addr, h wire.Header, payload []byte) []byte {
	buf := make([]byte, wire.MaxDatagram)
	n, err := wire.Encode(buf, h, payload)
	if err != nil {
		s.log.Error("codificando resposta", "tipo", h.Type, "erro", err)
		return nil
	}
	s.conn.WriteTo(buf[:n], addr)
	return buf[:n]
}

func (s *Server) sweep(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, sess := range s.sessions {
		if sess.active == 0 && now.Sub(sess.lastSeen) > s.cfg.SessionIdle {
			delete(s.sessions, id)
			s.log.Debug("sessao expirada", "sessao", fmt.Sprintf("%016x", id))
		}
	}
	for k, f := range s.finished {
		if now.After(f.expires) {
			delete(s.finished, k)
		}
	}
}
