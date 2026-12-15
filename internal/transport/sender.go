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

type blockState struct {
	sentAt   time.Time // ultimo envio
	deadline time.Time
	retries  int  // conta para o backoff
	resent   bool // regra de Karn: nao amostra RTT deste bloco
}

// Um unico laco de eventos e dono de toda a janela, entao nao ha locks; a
// goroutine leitora so repassa datagramas. Goroutine/timer por bloco foi
// evitado porque com janela grande vira muita sincronizacao por pouco ganho.
func Send(ctx context.Context, conn PacketConn, peer net.Addr, ids IDs,
	src io.ReaderAt, size int64, cfg Config) (Stats, error) {

	cfg = cfg.withDefaults()
	total := files.NumBlocks(size)
	st := Stats{Blocks: total, Bytes: size}
	rtt := &rttAccumulator{}
	start := time.Now()

	in := make(chan inbound, 256)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		readLoop(conn, ids, in, stop, &st.Corrupt)
	}()
	defer func() {
		close(stop) // a leitora termina em ate readPoll
		<-done      // st.Corrupt so pode ser lido depois disso
		conn.SetReadDeadline(time.Time{})
	}()

	block := make([]byte, files.BlockSize)
	out := make([]byte, wire.MaxDatagram)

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
	// Comeca com 1 e aprende a janela real no primeiro ACK. Se a janela local
	// for maior que a do par (ex.: servidor W=32, cliente W=1), mandar tudo de
	// uma vez encheria o receptor de blocos descartados sem ACK, e cada um
	// viraria retransmissao.
	peerWindow := uint32(1)
	// Maior janela ja anunciada, ou seja, o tamanho do buffer do receptor. Como
	// sendBase <= rcvBase, nunca passar de sendBase+peerMax garante que nada cai
	// fora da janela do receptor, mesmo se um ACK antigo chegar atrasado com
	// uma janela desatualizada.
	peerMax := uint32(1)
	lastProgress := time.Now()

	effWindow := func() uint32 {
		w := uint32(cfg.Window)
		if peerWindow < w {
			w = peerWindow
		}
		if w == 0 {
			w = 1 // sonda: sem isso, janela 0 travaria para sempre (nenhum ACK novo chegaria)
		}
		return w
	}

	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	// st.Corrupt fica fora da amostra ao vivo: e escrito pela goroutine
	// leitora e ler aqui seria corrida de dados.
	emit := func(finished bool) {
		if cfg.OnProgress == nil {
			return
		}
		elapsed := time.Since(start)
		doneBytes := int64(sendBase) * int64(files.BlockSize)
		if doneBytes > size {
			doneBytes = size
		}
		var mbps float64
		if elapsed > 0 {
			mbps = float64(doneBytes) * 8 / elapsed.Seconds() / 1e6
		}
		snap := Snapshot{
			Role: "emissor", Blocks: total, Bytes: size, Done: sendBase,
			Elapsed: elapsed, ThroughputMbps: mbps,
			Window: effWindow(), PeerWindow: peerWindow, Inflight: uint32(len(inflight)),
			DataSent: st.DataSent, Retransmissions: st.Retransmissions, AcksReceived: st.AcksReceived,
			RTTSamples: rtt.n, Finished: finished,
		}
		if rtt.n > 0 {
			snap.RTTMin, snap.RTTMax, snap.RTTAvg = rtt.min, rtt.max, rtt.sum/time.Duration(rtt.n)
		}
		cfg.OnProgress(snap)
	}
	emit(false)

	for sendBase < total {
		// A janela anunciada limita os blocos sem ACK, nao a distancia ate
		// sendBase: ela ja desconta o que o receptor guardou fora de ordem, e
		// medir a partir de sendBase contaria esses blocos duas vezes. Com dois
		// buracos na mesma janela o emissor ficava parado ate o segundo ser
		// retransmitido, o que derrubava o throughput com perda.
		for nextSeq < total && uint32(len(inflight)) < effWindow() && nextSeq-sendBase < peerMax {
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
				peerMax = max(peerMax, peerWindow)
				seq := m.h.Ack
				bs, ok := inflight[seq]
				if !ok {
					break // ACK velho ou duplicado: so serviu para atualizar peerWindow
				}
				if !bs.resent {
					sample := time.Since(bs.sentAt)
					rtt.add(sample)
					rto.Sample(sample)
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
			emit(false)
			if time.Since(lastProgress) > cfg.Idle {
				rtt.fill(&st)
				return st, fmt.Errorf("%w: sem ACK por %v", ErrTimeout, cfg.Idle)
			}
		case <-ctx.Done():
			rtt.fill(&st)
			return st, ctx.Err()
		}
	}

	err := sendFin(ctx, conn, peer, ids, total, in, out, rto, cfg)
	rtt.fill(&st)
	st.Duration = time.Since(start)
	emit(true)
	return st, err
}

func retransmitExpired(now time.Time, inflight map[uint32]*blockState, rto *rtoEstimator,
	maxRetries int, sendBlock func(uint32) error, st *Stats) error {
	for seq, bs := range inflight {
		if now.Before(bs.deadline) {
			continue
		}
		if bs.retries >= maxRetries {
			return fmt.Errorf("%w: bloco %d sem ACK apos %d retransmissoes", ErrTimeout, seq, maxRetries)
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

// O receptor confere o SHA-256 ao receber o FIN, entao a resposta pode ser
// ERROR em vez de FIN_ACK; por isso o FIN e um passo separado do fluxo de dados.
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
				continue // ACK atrasado: ignora
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
			break // timeout: retransmite o FIN
		}
	}
	return fmt.Errorf("%w: FIN sem confirmacao apos %d retransmissoes", ErrTimeout, cfg.MaxRetries)
}
