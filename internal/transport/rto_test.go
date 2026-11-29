package transport

import (
	"testing"
	"time"
)

const ms = time.Millisecond

func TestRTOFirstSample(t *testing.T) {
	r := newRTO(time.Second)
	if got := r.Base(); got != time.Second {
		t.Fatalf("Base sem amostra = %v, quer 1s", got)
	}
	// Primeira amostra: SRTT = R, RTTVAR = R/2, RTO = SRTT + 4·RTTVAR.
	r.Sample(100 * ms)
	if got := r.Base(); got != 300*ms {
		t.Fatalf("Base após 100ms = %v, quer 300ms", got)
	}
}

func TestRTOSequence(t *testing.T) {
	r := newRTO(time.Second)
	r.Sample(100 * ms) // SRTT=100, RTTVAR=50
	r.Sample(200 * ms) // RTTVAR=(3·50+100)/4=62.5; SRTT=(7·100+200)/8=112.5
	// RTO = 112.5 + max(G, 4·62.5) = 112.5 + 250 = 362.5ms
	if got := r.Base(); got != 362500*time.Microsecond {
		t.Fatalf("Base = %v, quer 362.5ms", got)
	}
}

func TestRTOFloorAndCeil(t *testing.T) {
	r := newRTO(time.Second) // piso 200ms
	r.Sample(10 * ms)        // RTO calculado = 10 + 4·5 = 30ms, abaixo do piso
	if got := r.Base(); got != 200*ms {
		t.Fatalf("Base = %v, quer piso 200ms", got)
	}
	r2 := newRTO(time.Second)
	r2.Sample(2 * time.Second) // RTO = 2s + 4·1s = 6s, acima do teto
	if got := r2.Base(); got != rtoCeil {
		t.Fatalf("Base = %v, quer teto %v", got, rtoCeil)
	}
}

func TestRTOBackoff(t *testing.T) {
	r := newRTO(20 * ms) // piso acompanha o inicial pequeno (testes rápidos)
	if got := r.Base(); got != 20*ms {
		t.Fatalf("Base = %v, quer 20ms", got)
	}
	cases := []struct {
		retries int
		want    time.Duration
	}{{0, 20 * ms}, {1, 40 * ms}, {2, 80 * ms}, {3, 160 * ms}}
	for _, c := range cases {
		if got := r.Backoff(c.retries); got != c.want {
			t.Errorf("Backoff(%d) = %v, quer %v", c.retries, got, c.want)
		}
	}
	// Backoff nunca passa do teto.
	if got := r.Backoff(1000); got != rtoCeil {
		t.Errorf("Backoff(1000) = %v, quer teto %v", got, rtoCeil)
	}
}
