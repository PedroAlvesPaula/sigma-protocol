// Package xfer so reexporta internal/transport. Existe para manter estavel o
// contrato de docs/integracao.md (xfer.Send/xfer.Receive) enquanto o
// transporte evoluia separado da aplicacao.
//
// Cobre apenas DATA/ACK e FIN/FIN_ACK; META e o Transfer ID sao negociados
// antes pela aplicacao.
package xfer

import (
	"context"
	"io"
	"net"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/transport"
)

type (
	IDs    = transport.IDs
	Config = transport.Config
	Stats  = transport.Stats
)

var DefaultConfig = transport.DefaultConfig

var ErrTimeout = transport.ErrTimeout

func Send(ctx context.Context, conn transport.PacketConn, peer net.Addr, ids IDs,
	src io.ReaderAt, size int64, cfg Config) (Stats, error) {
	return transport.Send(ctx, conn, peer, ids, src, size, cfg)
}

// finalize roda depois do FIN, antes do FIN_ACK, para que uma falha (ex.:
// SHA-256 diferente) ainda possa virar ERROR para o emissor. Se Receive
// falhar, o chamador deve descartar dst.
func Receive(ctx context.Context, conn transport.PacketConn, peer net.Addr, ids IDs,
	dst io.Writer, size int64, cfg Config, finalize func() error) (Stats, error) {
	return transport.Receive(ctx, conn, peer, ids, dst, size, cfg, finalize)
}
