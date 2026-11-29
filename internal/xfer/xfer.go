// Package xfer é a fronteira entre a aplicação (cliente/servidor) e o
// transporte confiável.
//
// A implementação real vive em internal/transport (Selective Repeat: janela
// deslizante, retransmissão seletiva por timeout, buffer de reordenação, RTO
// adaptativo e métricas). Este pacote é apenas um shim fino que reexporta os
// tipos e as funções, para que cliente, servidor e CLIs continuem referenciando
// `xfer.Send`/`xfer.Receive` como no contrato de docs/integracao.md.
//
// Fase coberta: DATA/ACK e FIN/FIN_ACK de uma transferência já negociada. META
// e a escolha do Transfer ID são feitos antes, pela aplicação (controle).
package xfer

import (
	"context"
	"io"
	"net"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/transport"
)

// IDs, Config e Stats são os tipos do transporte, reexportados.
type (
	IDs    = transport.IDs
	Config = transport.Config
	Stats  = transport.Stats
)

// DefaultConfig são os valores usados quando um campo de Config vem zerado.
var DefaultConfig = transport.DefaultConfig

// ErrTimeout indica que o par parou de responder.
var ErrTimeout = transport.ErrTimeout

// Send envia size bytes de src como a transferência ids para peer. Retorna
// quando o receptor confirma o FIN (FIN_ACK), quando o receptor envia ERROR
// (*proto.RemoteError, por exemplo HASH_MISMATCH) ou em timeout/cancelamento.
func Send(ctx context.Context, conn transport.PacketConn, peer net.Addr, ids IDs,
	src io.ReaderAt, size int64, cfg Config) (Stats, error) {
	return transport.Send(ctx, conn, peer, ids, src, size, cfg)
}

// Receive recebe a transferência ids de peer e escreve os size bytes em dst,
// em ordem. Ao receber o FIN com todos os blocos gravados, chama finalize
// (tipicamente files.Sink.Commit, que confere o SHA-256): se finalize falhar,
// envia ERROR com o código correspondente e retorna o erro; senão envia FIN_ACK.
//
// Se Receive retornar erro, quem chamou deve descartar dst (Sink.Abort).
func Receive(ctx context.Context, conn transport.PacketConn, peer net.Addr, ids IDs,
	dst io.Writer, size int64, cfg Config, finalize func() error) (Stats, error) {
	return transport.Receive(ctx, conn, peer, ids, dst, size, cfg, finalize)
}
