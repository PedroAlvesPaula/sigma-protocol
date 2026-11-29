package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/proto"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

// blockState guarda o estado de um bloco em trânsito (enviado, ainda não
// confirmado).
type blockState struct {
	sentAt    time.Time // instante do último envio (para amostrar RTT e calcular o prazo)
	deadline  time.Time // quando retransmitir
	retries   int       // retransmissões já feitas
	resent    bool      // já foi retransmitido ao menos uma vez (regra de Karn)
}

// Send envia os size bytes de src como a transferência ids para peer, usando
// Selective Repeat: mantém até min(janela local, janela anunciada) blocos em
// trânsito, retransmite por timeout apenas os blocos vencidos e desliza a base
// conforme os ACKs chegam. Retorna quando o receptor confirma o FIN (FIN_ACK),
// quando o receptor envia ERROR (*proto.RemoteError) ou em timeout/cancelamento.
//
// Um único laço de eventos é dono de toda a janela; uma goroutine separada só
// lê o socket e entrega os ACKs por canal. Não há goroutine por bloco.
func Send(ctx context.Context, conn PacketConn, peer net.Addr, ids IDs,
	src io.ReaderAt, size int64, cfg Config) (Stats, error) {

	cfg = cfg.withDefaults()
	total := files.NumBlocks(size)
	st := Stats{Blocks: total, Bytes: size}
	rtt := &rttAccumulator{}
	start := time.Now()

	// Goroutine leitora: lê o socket e entrega ACK/FIN_ACK/ERROR por `in`.
	in := make(chan inbound, 256)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		readLoop(conn, ids, in, stop, &st.Corrupt)
	}()
	defer func() {
		close(stop)                       // a leitora termina em até readPoll
		<-done                            // garante o fim da leitora antes de ler st.Corrupt
		conn.SetReadDeadline(time.Time{}) // restaura
	}()

	block := make([]byte, files.BlockSize)
	out := make([]byte, wire.MaxDatagram)

	// sendBlock lê o bloco seq do arquivo e o envia como DATA.
	sendBlock := func(seq uint32) error {
		off, k := files.BlockRange(seq, size)
		if k > 0 {
			if _, err := src.ReadAt(block[:k], off); err != nil && !errors.Is(err, io.EOF) {
				return fmt.Errorf("transport: lendo bloco %d: %w", seq, err)
			}
		}
		h := wire.Header{Type: wire.TypeData, SessionID: ids.Session, TransferID: ids.Transfer, Seq: seq}
		n, err := wire.Encode(out, h, block[:k])
		if err != nil {
			return err
		}
		if _, err := conn.WriteTo(out[:n], peer); err != nil {
			return err
		}
		st.DataSent++
		return nil
	}

	rto := newRTO(cfg.RTO)
	inflight := make(map[uint32]*blockState)
	var sendBase, nextSeq uint32
	// Começa conservador: envia 1 bloco e aprende a janela real do receptor pelo
	// primeiro ACK (cada ACK traz o espaço livre do buffer do par). Assim o
	// emissor nunca ultrapassa a capacidade do receptor — importante quando a
	// janela local é maior que a do par (ex.: servidor W=32, cliente W=1), em que
	// enviar demais encheria de blocos que o receptor descarta sem ACK.
	peerWindow := uint32(1)
	lastProgress := time.Now()

	// effWindow é a janela efetiva: a menor entre a local e a anunciada,
	// com no mínimo 1 (sonda de janela zero).
	effWindow := func() uint32 {
		w := uint32(cfg.Window)
		if peerWindow < w {
			w = peerWindow
		}
		if w == 0 {
			w = 1 // sonda: mantém um bloco em trânsito mesmo com janela anunciada 0
		}
		return w
	}

	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	// Fase de dados.
	for sendBase < total {
		// Envia enquanto houver espaço na janela.
		for nextSeq < total && nextSeq < sendBase+effWindow() {
			if err := sendBlock(nextSeq); err != nil {
				return st, err
			}
			now := time.Now()
			inflight[nextSeq] = &blockState{sentAt: now, deadline: now.Add(rto.Base())}
			nextSeq++
		}

		select {
		case m := <-in:
			switch m.h.Type {
			case wire.TypeAck:
				peerWindow = m.h.Window
				seq := m.h.Ack
				bs, ok := inflight[seq]
				if !ok {
					break // ACK fora da janela ou duplicado: só serviu para atualizar peerWindow
				}
				if !bs.resent { // regra de Karn: só amostra blocos nunca retransmitidos
					rtt.add(time.Since(bs.sentAt))
				}
				delete(inflight, seq)
				st.AcksReceived++
				for sendBase < nextSeq {
					if _, stillInflight := inflight[sendBase]; stillInflight {
						break
					}
					sendBase++
				}
				lastProgress = time.Now()
			case wire.TypeError:
				rtt.fill(&st)
				return st, proto.ParseError(m.payload)
			}
		case now := <-ticker.C:
			if err := retransmitExpired(now, inflight, rto, cfg.MaxRetries, sendBlock, &st); err != nil {
				rtt.fill(&st)
				return st, err
			}
			if time.Since(lastProgress) > cfg.Idle {
				rtt.fill(&st)
				return st, fmt.Errorf("%w: sem ACK por %v", ErrTimeout, cfg.Idle)
			}
		case <-ctx.Done():
			rtt.fill(&st)
			return st, ctx.Err()
		}
	}

	// Fase de encerramento: FIN com retransmissão até FIN_ACK.
	err := sendFin(ctx, conn, peer, ids, total, in, out, rto, cfg)
	rtt.fill(&st)
	st.Duration = time.Since(start)
	return st, err
}

// retransmitExpired reenvia os blocos cujo prazo venceu até now, aplicando
// backoff exponencial por bloco. Desiste (ErrTimeout) se um bloco exceder
// MaxRetries.
func retransmitExpired(now time.Time, inflight map[uint32]*blockState, rto *rtoEstimator,
	maxRetries int, sendBlock func(uint32) error, st *Stats) error {
	for seq, bs := range inflight {
		if now.Before(bs.deadline) {
			continue
		}
		if bs.retries >= maxRetries {
			return fmt.Errorf("%w: bloco %d sem ACK após %d retransmissões", ErrTimeout, seq, maxRetries)
		}
		if err := sendBlock(seq); err != nil {
			return err
		}
		st.Retransmissions++
		bs.retries++
		bs.resent = true
		bs.sentAt = now
		bs.deadline = now.Add(rto.Backoff(bs.retries))
	}
	return nil
}

// sendFin envia FIN (Seq = total de blocos) e espera o FIN_ACK correspondente,
// retransmitindo por timeout. Um ERROR do par é devolvido como *proto.RemoteError.
func sendFin(ctx context.Context, conn PacketConn, peer net.Addr, ids IDs, total uint32,
	in <-chan inbound, out []byte, rto *rtoEstimator, cfg Config) error {

	fin := wire.Header{Type: wire.TypeFin, SessionID: ids.Session, TransferID: ids.Transfer, Seq: total}
	n, err := wire.Encode(out, fin, nil)
	if err != nil {
		return err
	}
	for try := 0; try <= cfg.MaxRetries; try++ {
		if _, err := conn.WriteTo(out[:n], peer); err != nil {
			return err
		}
		timer := time.NewTimer(rto.Backoff(try))
		for {
			select {
			case m := <-in:
				if m.h.Type == wire.TypeError {
					timer.Stop()
					return proto.ParseError(m.payload)
				}
				if m.h.Type == wire.TypeFinAck && m.h.Ack == total {
					timer.Stop()
					return nil
				}
				continue // ACK atrasado etc.: ignora e continua esperando
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
			break // timeout: retransmite o FIN
		}
	}
	return fmt.Errorf("%w: FIN sem confirmação após %d retransmissões", ErrTimeout, cfg.MaxRetries)
}
