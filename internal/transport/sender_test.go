package transport

import (
	"bytes"
	"testing"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
)

// RTO curto para os testes com perda nao demorarem.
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
			t.Fatalf("size %d: conteudo recebido difere (%d bytes)", size, len(res.received))
		}
		n := files.NumBlocks(int64(size))
		if res.send.Retransmissions != 0 {
			t.Errorf("size %d: retransmissoes = %d, quer 0", size, res.send.Retransmissions)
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

// Se o emissor ignorar a janela anunciada, o receptor descarta o excesso sem
// ACK e isso vira uma tempestade de retransmissoes. Sem perda, nao pode haver
// nenhuma retransmissao nem descarte.
func TestAsymmetricWindow(t *testing.T) {
	data := makeData(40 * blockSize)
	res := runXfer(t, data, fast(32), fast(1), nil, nil) // emissor 32, receptor 1
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("sendErr=%v recvErr=%v", res.sendErr, res.recvErr)
	}
	if !bytes.Equal(res.received, data) {
		t.Fatal("conteudo difere")
	}
	if res.send.Retransmissions != 0 {
		t.Errorf("retransmissoes = %d, quer 0 (emissor respeitou a janela do receptor)", res.send.Retransmissions)
	}
	if res.recv.OutOfWindow != 0 {
		t.Errorf("fora-da-janela = %d, quer 0", res.recv.OutOfWindow)
	}
}

// Selective Repeat: so o bloco perdido volta, nao a janela inteira.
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
		t.Fatal("conteudo difere")
	}
	if res.send.Retransmissions != 1 {
		t.Errorf("retransmissoes = %d, quer exatamente 1 (so o bloco 2)", res.send.Retransmissions)
	}
	if got := tap.dataSends(2); got != 2 {
		t.Errorf("bloco 2 enviado %d vezes, quer 2", got)
	}
	for seq := uint32(0); seq < 10; seq++ {
		if seq == 2 {
			continue
		}
		if got := tap.dataSends(seq); got != 1 {
			t.Errorf("bloco %d enviado %d vezes, quer 1 (nao deveria ser retransmitido)", seq, got)
		}
	}
}

// Dois buracos na mesma janela: quando o primeiro e resolvido, sendBase anda
// ate o segundo e o emissor tem que poder usar a janela a partir dali. A
// versao antiga contava os blocos guardados depois do segundo buraco duas
// vezes (na janela anunciada e na distancia ate sendBase) e ficava parada
// ate o segundo buraco ser retransmitido de novo.
func TestSenderKeepsWindowOpenAfterLoss(t *testing.T) {
	const w, h1, h2 = 16, 20, 24
	data := makeData(60 * blockSize)
	cfg := fast(w)
	cfg.RTO = 200 * ms // retransmissoes bem depois de a janela encher
	var tap *tapConn
	res := runXfer(t, data, cfg, cfg,
		func(c PacketConn) PacketConn {
			tap = newTap(c)
			tap.dropData[h1] = 1
			tap.dropData[h2] = 2 // a primeira retransmissao de h2 tambem se perde
			return tap
		},
		nil)
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("sendErr=%v recvErr=%v", res.sendErr, res.recvErr)
	}
	if !bytes.Equal(res.received, data) {
		t.Fatal("conteudo difere")
	}
	// Entre a primeira retransmissao (que resolve h1) e a segunda de h2,
	// sendBase fica em h2 e cabem os blocos ate h2+w-1.
	var last uint32
	sendsH2 := 0
	for _, seq := range tap.order {
		if seq == h2 {
			if sendsH2++; sendsH2 == 3 {
				break
			}
		}
		last = max(last, seq)
	}
	if last != h2+w-1 {
		t.Errorf("maior bloco antes da 2a retransmissao de %d = %d, quer %d", h2, last, h2+w-1)
	}
	if res.recv.OutOfWindow != 0 {
		t.Errorf("fora-da-janela = %d, quer 0", res.recv.OutOfWindow)
	}
}

// O RTO tem que se adaptar ao RTT medido. Antes as amostras iam so para as
// metricas e o estimador ficava preso no valor inicial: com -rto 1s, cada
// perda custava 1 s mesmo num enlace de 10 ms.
func TestSenderRTOAdapts(t *testing.T) {
	data := makeData(200 * blockSize)
	cfg := fast(16)
	cfg.RTO = time.Second
	start := time.Now()
	res := runXfer(t, data, cfg, cfg,
		func(c PacketConn) PacketConn {
			tap := newTap(delayed(c, 5*ms))
			tap.dropData[150] = 1 // depois de muitas amostras de RTT
			return tap
		},
		func(c PacketConn) PacketConn { return delayed(c, 5*ms) })
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("sendErr=%v recvErr=%v", res.sendErr, res.recvErr)
	}
	if res.send.Retransmissions != 1 {
		t.Fatalf("retransmissoes = %d, quer 1", res.send.Retransmissions)
	}
	// RTO adaptado fica no piso de 200 ms; preso no inicial seria >= 1 s.
	if el := time.Since(start); el > 800*ms {
		t.Errorf("transferencia levou %v; a perda esperou o RTO inicial em vez do adaptado", el)
	}
}

// Perda de ACK: o receptor precisa responder a duplicata com novo ACK, senao o
// emissor retransmite para sempre.
func TestSenderAckLossRecovery(t *testing.T) {
	data := makeData(6 * blockSize)
	res := runXfer(t, data, fast(4), fast(4), nil,
		func(c PacketConn) PacketConn { tap := newTap(c); tap.dropAck[0] = 1; return tap })
	if res.sendErr != nil || res.recvErr != nil {
		t.Fatalf("sendErr=%v recvErr=%v", res.sendErr, res.recvErr)
	}
	if !bytes.Equal(res.received, data) {
		t.Fatal("conteudo difere")
	}
	if res.recv.Duplicates == 0 {
		t.Error("esperava ao menos uma duplicata no receptor (DATA 0 reenviado)")
	}
}

// Com RTT artificial, janela grande tem que ganhar de W=1 (stop-and-wait).
func TestWindowSpeedup(t *testing.T) {
	if testing.Short() {
		t.Skip("pulado em -short")
	}
	data := makeData(200 * blockSize)
	const halfRTT = 2 * ms // RTT ~ 4ms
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
	t.Logf("W=1: %v   W=64: %v   (%.1fx)", r1.send.Duration.Round(ms),
		rN.send.Duration.Round(ms), float64(r1.send.Duration)/float64(rN.send.Duration))
	if r1.send.Duration < 5*rN.send.Duration {
		t.Errorf("W=64 deveria ser >=5x mais rapido: W=1=%v W=64=%v",
			r1.send.Duration, rN.send.Duration)
	}
}
