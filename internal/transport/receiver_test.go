package transport

import (
	"bytes"
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/wire"
)

// recvDriver dirige um Receive manualmente: injeta DATA/FIN numa ponta e lê o
// que o receptor responde, para testar o buffer de reordenação de forma
// determinística (sem um emissor real).
type recvDriver struct {
	t    *testing.T
	a    PacketConn // ponta do teste
	data []byte
	size int64
	out  []byte
	dst  *writerTo
	done chan struct{}
	st   Stats
	err  error
}

func startReceiver(t *testing.T, data []byte, cfg Config) *recvDriver {
	t.Helper()
	a, b := Pipe(0)
	ids := IDs{Session: 1, Transfer: 1}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	d := &recvDriver{t: t, a: a, data: data, size: int64(len(data)),
		out: make([]byte, wire.MaxDatagram), dst: &writerTo{}, done: make(chan struct{})}
	go func() {
		defer close(d.done)
		d.st, d.err = Receive(ctx, b, a.LocalAddr(), ids, d.dst, d.size, cfg, func() error { return nil })
	}()
	return d
}

func (d *recvDriver) sendData(seq uint32) {
	off, k := files.BlockRange(seq, d.size)
	h := wire.Header{Type: wire.TypeData, SessionID: 1, TransferID: 1, Seq: seq}
	n, err := wire.Encode(d.out, h, d.data[off:off+int64(k)])
	if err != nil {
		d.t.Fatal(err)
	}
	d.a.WriteTo(d.out[:n], d.a.LocalAddr())
}

func (d *recvDriver) sendFin() {
	total := files.NumBlocks(d.size)
	h := wire.Header{Type: wire.TypeFin, SessionID: 1, TransferID: 1, Seq: total}
	n, _ := wire.Encode(d.out, h, nil)
	d.a.WriteTo(d.out[:n], d.a.LocalAddr())
}

func (d *recvDriver) finish() (Stats, error) {
	<-d.done
	return d.st, d.err
}

func TestReceiverReorder(t *testing.T) {
	data := makeData(20 * blockSize)
	d := startReceiver(t, data, fast(32))
	rng := rand.New(rand.NewPCG(1, 2))
	perm := rng.Perm(20)
	for _, seq := range perm {
		d.sendData(uint32(seq))
	}
	d.sendFin()
	st, err := d.finish()
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if !bytes.Equal(d.dst.bytes(), data) {
		t.Fatal("arquivo escrito difere do original sob reordenação")
	}
	if st.Duplicates != 0 || st.OutOfWindow != 0 {
		t.Errorf("duplicatas=%d fora-da-janela=%d, quer 0", st.Duplicates, st.OutOfWindow)
	}
	if st.DataReceived != 20 {
		t.Errorf("dataReceived=%d, quer 20", st.DataReceived)
	}
}

func TestReceiverDuplicate(t *testing.T) {
	data := makeData(3 * blockSize)
	d := startReceiver(t, data, fast(8))
	d.sendData(0)
	d.sendData(0) // duplicata do que já foi gravado
	d.sendData(1)
	d.sendData(2)
	d.sendFin()
	st, err := d.finish()
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if !bytes.Equal(d.dst.bytes(), data) {
		t.Fatal("conteúdo difere (duplicata pode ter sido gravada duas vezes)")
	}
	if st.Duplicates != 1 {
		t.Errorf("duplicatas=%d, quer 1", st.Duplicates)
	}
	if st.DataReceived != 3 {
		t.Errorf("dataReceived=%d, quer 3", st.DataReceived)
	}
}

func TestReceiverOutOfWindow(t *testing.T) {
	data := makeData(4 * blockSize)
	d := startReceiver(t, data, fast(2)) // janela 2: [rcvBase, rcvBase+2)
	d.sendData(2)                        // rcvBase=0, 2 >= 0+2: fora da janela
	d.sendData(0)
	d.sendData(1) // rcvBase avança para 2
	d.sendData(2) // agora dentro de [2,4)
	d.sendData(3)
	d.sendFin()
	st, err := d.finish()
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if !bytes.Equal(d.dst.bytes(), data) {
		t.Fatal("conteúdo difere")
	}
	if st.OutOfWindow != 1 {
		t.Errorf("fora-da-janela=%d, quer 1", st.OutOfWindow)
	}
	if st.DataReceived != 4 {
		t.Errorf("dataReceived=%d, quer 4", st.DataReceived)
	}
}
