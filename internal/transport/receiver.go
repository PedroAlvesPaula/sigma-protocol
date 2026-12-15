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

// So o prefixo contiguo e escrito em dst; blocos fora de ordem esperam num
// buffer limitado a cfg.Window. Escrever em ordem deixa o Sink calcular o
// SHA-256 em streaming, e limitar o buffer fixa o uso de memoria. Cada ACK
// anuncia o espaco livre (controle de fluxo).
//
// Diferente do emissor, aqui nao ha timer proprio: o receptor so reage ao que
// chega, entao uma goroutine so, lendo direto do socket, basta.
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

	var lastEmit time.Time
	emit := func(finished bool) {
		if cfg.OnProgress == nil {
			return
		}
		var elapsed time.Duration
		if !start.IsZero() {
			elapsed = time.Since(start)
		}
		doneBytes := int64(rcvBase) * int64(files.BlockSize)
		if doneBytes > size {
			doneBytes = size
		}
		var mbps float64
		if elapsed > 0 {
			mbps = float64(doneBytes) * 8 / elapsed.Seconds() / 1e6
		}
		cfg.OnProgress(Snapshot{
			Role: "receptor", Blocks: total, Bytes: size, Done: rcvBase,
			Elapsed: elapsed, ThroughputMbps: mbps,
			Window:       window - uint32(len(bufm)),
			DataReceived: st.DataReceived, Duplicates: st.Duplicates,
			OutOfWindow: st.OutOfWindow, Corrupt: st.Corrupt,
			Finished: finished,
		})
		lastEmit = time.Now()
	}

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
				// Duplicata: o ACK anterior provavelmente se perdeu, reenvia.
				st.Duplicates++
				reply(wire.Header{Type: wire.TypeAck, Ack: h.Seq, Window: window - uint32(len(bufm))})
			case h.Seq < rcvBase+window:
				// Tamanho tem que bater com o META; senao o arquivo final teria o tamanho errado.
				if _, k := files.BlockRange(h.Seq, size); k != len(p) {
					continue
				}
				if _, have := bufm[h.Seq]; have {
					st.Duplicates++
				} else {
					bufm[h.Seq] = append([]byte(nil), p...) // p aponta para buf, que sera reutilizado
					st.DataReceived++
				}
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
				// Fora da janela: sem ACK, para o emissor nao achar que o bloco foi guardado.
				st.OutOfWindow++
			}
			if time.Since(lastEmit) >= 50*time.Millisecond {
				emit(false)
			}
		case wire.TypeFin:
			if h.Seq != total || rcvBase != total {
				continue // FIN antes da hora: o emissor vai repetir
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
			emit(true)
			linger(ctx, conn, buf, ids, cfg.Linger, &st.Corrupt, func() {
				reply(wire.Header{Type: wire.TypeFinAck, Ack: total})
			})
			return st, nil
		case wire.TypeError:
			return st, proto.ParseError(p)
		}
	}
}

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

// Se o FIN_ACK se perder, o emissor repete o FIN e ficaria esperando ate dar
// timeout. Responder por mais um tempo evita que um envio bem-sucedido seja
// reportado como falha.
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
