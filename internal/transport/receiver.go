package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/proto"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

// Receive recebe a transferência ids de peer e escreve os size bytes em dst,
// em ordem. Mantém um buffer de reordenação limitado à janela (cfg.Window):
// blocos fora de ordem são guardados e só o prefixo contíguo é escrito em dst.
// Cada ACK anuncia o espaço livre do buffer (controle de fluxo).
//
// Ao receber o FIN com todos os blocos gravados, chama finalize (tipicamente
// files.Sink.Commit, que confere o SHA-256 e publica o arquivo): se finalize
// falhar, envia ERROR com proto.CodeFor(err) no lugar do FIN_ACK e retorna o
// erro; senão envia FIN_ACK e responde FINs repetidos por cfg.Linger.
//
// Um único goroutine é dono de todo o estado (rcvBase e buffer).
func Receive(ctx context.Context, conn PacketConn, peer net.Addr, ids IDs,
	dst io.Writer, size int64, cfg Config, finalize func() error) (Stats, error) {

	cfg = cfg.withDefaults()
	total := files.NumBlocks(size)
	window := uint32(cfg.Window)
	st := Stats{Blocks: total, Bytes: size}
	defer conn.SetReadDeadline(time.Time{})

	buf := make([]byte, 64*1024)
	out := make([]byte, wire.MaxDatagram)
	reply := func(h wire.Header) {
		h.SessionID, h.TransferID = ids.Session, ids.Transfer
		if n, err := wire.Encode(out, h, nil); err == nil {
			conn.WriteTo(out[:n], peer)
		}
	}
	replyErr := func(ackSeq uint32, err error) {
		h := wire.Header{Type: wire.TypeError, SessionID: ids.Session, TransferID: ids.Transfer, Ack: ackSeq}
		if n, encErr := wire.Encode(out, h, proto.ErrorPayload(proto.CodeFor(err), err.Error())); encErr == nil {
			conn.WriteTo(out[:n], peer)
		}
	}

	bufm := make(map[uint32][]byte)
	var rcvBase uint32
	var start time.Time

	for {
		h, p, err := readOne(ctx, conn, buf, ids, time.Now().Add(cfg.Idle), &st.Corrupt)
		if err != nil {
			return st, err
		}
		switch h.Type {
		case wire.TypeData:
			if start.IsZero() {
				start = time.Now()
			}
			switch {
			case h.Seq < rcvBase:
				// Duplicata antiga: o ACK anterior pode ter se perdido. Reenvia o ACK.
				st.Duplicates++
				reply(wire.Header{Type: wire.TypeAck, Ack: h.Seq, Window: window - uint32(len(bufm))})
			case h.Seq < rcvBase+window:
				// Dentro da janela. Valida o tamanho do bloco contra o META.
				if _, k := files.BlockRange(h.Seq, size); k != len(p) {
					continue // tamanho incoerente: descarta sem ACK
				}
				if _, have := bufm[h.Seq]; have {
					st.Duplicates++ // já estava no buffer
				} else {
					bufm[h.Seq] = append([]byte(nil), p...) // cópia: p aponta para buf
					st.DataReceived++
				}
				// Escreve o prefixo contíguo.
				for {
					b, ok := bufm[rcvBase]
					if !ok {
						break
					}
					if _, werr := dst.Write(b); werr != nil {
						replyErr(h.Seq, werr)
						return st, werr
					}
					delete(bufm, rcvBase)
					rcvBase++
				}
				reply(wire.Header{Type: wire.TypeAck, Ack: h.Seq, Window: window - uint32(len(bufm))})
			default:
				// h.Seq >= rcvBase+window: fora da janela. Descarta sem ACK.
				st.OutOfWindow++
			}
		case wire.TypeFin:
			if h.Seq != total || rcvBase != total {
				continue // FIN prematuro: ainda faltam blocos. O emissor insiste.
			}
			if start.IsZero() {
				start = time.Now()
			}
			if err := finalize(); err != nil {
				replyErr(h.Seq, err)
				st.Duration = time.Since(start)
				return st, err
			}
			reply(wire.Header{Type: wire.TypeFinAck, Ack: total})
			st.Duration = time.Since(start)
			linger(ctx, conn, buf, ids, cfg.Linger, &st.Corrupt, func() {
				reply(wire.Header{Type: wire.TypeFinAck, Ack: total})
			})
			return st, nil
		case wire.TypeError:
			return st, proto.ParseError(p)
		}
	}
}

// readOne devolve o próximo datagrama válido desta transferência, lido do
// socket. Datagramas corrompidos são contados em corrupt; os de outras
// transferências são ignorados. Retorna ErrTimeout se nada chegar até deadline
// e ctx.Err() em cancelamento.
func readOne(ctx context.Context, conn PacketConn, buf []byte, ids IDs,
	deadline time.Time, corrupt *uint64) (wire.Header, []byte, error) {
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	conn.SetReadDeadline(deadline)
	for {
		if err := ctx.Err(); err != nil {
			return wire.Header{}, nil, err
		}
		n, _, err := conn.ReadFrom(buf)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			if err := ctx.Err(); err != nil {
				return wire.Header{}, nil, err
			}
			return wire.Header{}, nil, ErrTimeout
		}
		if err != nil {
			return wire.Header{}, nil, err
		}
		h, p, derr := wire.Decode(buf[:n])
		if derr != nil {
			*corrupt++
			continue
		}
		if h.SessionID != ids.Session || h.TransferID != ids.Transfer {
			continue
		}
		return h, p, nil
	}
}

// linger responde a FINs repetidos (caso o FIN_ACK se perca) por d, chamando
// onFin a cada FIN. Erros encerram o linger silenciosamente.
func linger(ctx context.Context, conn PacketConn, buf []byte, ids IDs, d time.Duration,
	corrupt *uint64, onFin func()) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		h, _, err := readOne(ctx, conn, buf, ids, deadline, corrupt)
		if err != nil {
			return
		}
		if h.Type == wire.TypeFin {
			onFin()
		}
	}
}
