package transport

import (
	"bytes"
	"testing"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
)

// fast são parâmetros rápidos para os testes (RTO curto, piso acompanha).
func fast(window int) Config {
	return Config{Window: window, RTO: 20 * ms, MaxRetries: 20, Idle: 5 * time.Second, Linger: 50 * ms}
}

func TestTransferNoLoss(t *testing.T) {
	for _, size := range []int{0, 1, blockSize, blockSize + 1, 5*blockSize + 7, 64 * blockSize} {
		data := makeData(size)
		res := runXfer(t, data, fast(16), fast(16), nil, nil)
		if res.sendErr != nil || res.recvErr != nil {
			t.Fatalf("size %d: sendErr=%v recvErr=%v", size, res.sendErr, res.recvErr)
		}
		if !bytes.Equal(res.received, data) {
			t.Fatalf("size %d: conteúdo recebido difere (%d bytes)", size, len(res.received))
		}
		n := files.NumBlocks(int64(size))
		if res.send.Retransmissions != 0 {
			t.Errorf("size %d: retransmissões = %d, quer 0", size, res.send.Retransmissions)
		}
		if res.recv.OutOfWindow != 0 || res.recv.Duplicates != 0 {
			t.Errorf("size %d: fora-da-janela=%d duplicatas=%d, quer 0",
				size, res.recv.OutOfWindow, res.recv.Duplicates)
		}
		if res.send.AcksReceived != uint64(n) || res.recv.DataReceived != uint64(n) {
			t.Errorf("size %d: acks=%d dataRecv=%d, quer %d",
				size, res.send.AcksReceived, res.recv.DataReceived, n)
		}
	}
}

// Janela do emissor maior que a do receptor: o emissor não deve ultrapassar a
// janela anunciada pelo receptor (senão enche de blocos descartados sem ACK, o
// que causaria uma tempestade de retransmissões). Começando conservador e
// seguindo a janela anunciada, sem perda não há retransmissão nem descarte.
func TestAsymmetricWindow(t *testing.T) {
	data := makeData(40 * blockSize)
	res := runXfer(t, data, fast(32), fast(1), nil, nil) // emissor 32, receptor 1
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("sendErr=%v recvErr=%v", res.sendErr, res.recvErr)
	}
	if !bytes.Equal(res.received, data) {
		t.Fatal("conteúdo difere")
	}
	if res.send.Retransmissions != 0 {
		t.Errorf("retransmissões = %d, quer 0 (emissor respeitou a janela do receptor)", res.send.Retransmissions)
	}
	if res.recv.OutOfWindow != 0 {
		t.Errorf("fora-da-janela = %d, quer 0", res.recv.OutOfWindow)
	}
}

// Perda de DATA: só o bloco perdido é retransmitido (Selective Repeat), não a
// janela inteira.
func TestSenderSelectiveRetransmit(t *testing.T) {
	data := makeData(10 * blockSize) // seqs 0..9
	var tap *tapConn
	res := runXfer(t, data, fast(4), fast(4),
		func(c PacketConn) PacketConn { tap = newTap(c); tap.dropData[2] = 1; return tap },
		nil)
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("sendErr=%v recvErr=%v", res.sendErr, res.recvErr)
	}
	if !bytes.Equal(res.received, data) {
		t.Fatal("conteúdo difere")
	}
	if res.send.Retransmissions != 1 {
		t.Errorf("retransmissões = %d, quer exatamente 1 (só o bloco 2)", res.send.Retransmissions)
	}
	if got := tap.dataSends(2); got != 2 {
		t.Errorf("bloco 2 enviado %d vezes, quer 2", got)
	}
	for seq := uint32(0); seq < 10; seq++ {
		if seq == 2 {
			continue
		}
		if got := tap.dataSends(seq); got != 1 {
			t.Errorf("bloco %d enviado %d vezes, quer 1 (não deveria ser retransmitido)", seq, got)
		}
	}
}

// Perda de ACK: o emissor retransmite, o receptor reconhece a duplicata com um
// novo ACK e a transferência conclui.
func TestSenderAckLossRecovery(t *testing.T) {
	data := makeData(6 * blockSize)
	res := runXfer(t, data, fast(4), fast(4), nil,
		func(c PacketConn) PacketConn { tap := newTap(c); tap.dropAck[0] = 1; return tap })
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("sendErr=%v recvErr=%v", res.sendErr, res.recvErr)
	}
	if !bytes.Equal(res.received, data) {
		t.Fatal("conteúdo difere")
	}
	if res.recv.Duplicates == 0 {
		t.Error("esperava ao menos uma duplicata no receptor (DATA 0 reenviado)")
	}
}

// Janela deslizante acelera: com RTT artificial, W grande termina muito antes
// que W = 1 (stop-and-wait).
func TestWindowSpeedup(t *testing.T) {
	if testing.Short() {
		t.Skip("pulado em -short")
	}
	data := makeData(200 * blockSize)
	const halfRTT = 2 * ms // RTT ≈ 4ms
	wrap := func(c PacketConn) PacketConn { return delayed(c, halfRTT) }
	cfg1 := fast(1)
	cfg1.Idle = 30 * time.Second
	cfgN := fast(64)
	cfgN.Idle = 30 * time.Second

	r1 := runXfer(t, data, cfg1, cfg1, wrap, wrap)
	if r1.sendErr != nil || !bytes.Equal(r1.received, data) {
		t.Fatalf("W=1: err=%v ok=%v", r1.sendErr, bytes.Equal(r1.received, data))
	}
	rN := runXfer(t, data, cfgN, cfgN, wrap, wrap)
	if rN.sendErr != nil || !bytes.Equal(rN.received, data) {
		t.Fatalf("W=64: err=%v ok=%v", rN.sendErr, bytes.Equal(rN.received, data))
	}
	t.Logf("W=1: %v   W=64: %v   (%.1f×)", r1.send.Duration.Round(ms),
		rN.send.Duration.Round(ms), float64(r1.send.Duration)/float64(rN.send.Duration))
	if r1.send.Duration < 5*rN.send.Duration {
		t.Errorf("W=64 deveria ser ≥5× mais rápido: W=1=%v W=64=%v",
			r1.send.Duration, rN.send.Duration)
	}
}
