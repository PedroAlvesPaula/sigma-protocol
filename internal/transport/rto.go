package transport

import "time"

// RTO no estilo da RFC 6298:
//
//	SRTT   = 7/8 SRTT + 1/8 amostra
//	RTTVAR = 3/4 RTTVAR + 1/4 |SRTT - amostra|
//	RTO    = SRTT + max(G, 4*RTTVAR), limitado a [floor, ceil]
//
// O backoff exponencial e calculado por bloco (Backoff) em vez de alterar o
// estado aqui. Assim um bloco azarado nao infla o RTO dos outros, e o valor
// volta ao normal na proxima amostra valida. O emissor so amostra blocos
// nunca retransmitidos (regra de Karn), porque o ACK de um bloco reenviado
// nao diz a qual envio ele responde.
type rtoEstimator struct {
	srtt, rttvar time.Duration
	hasSample    bool

	initial time.Duration // RTO antes da primeira amostra
	floor   time.Duration // piso
	ceil    time.Duration // teto
}

const (
	rtoCeil    = 5 * time.Second
	rtoFloorHi = 200 * time.Millisecond // piso de producao (RFC 6298, secao 2.4)
	clockG     = time.Millisecond       // granularidade do relogio
)

// O piso so desce abaixo de 200 ms quando o RTO inicial configurado e menor,
// o que so acontece nos testes, que precisam recuperar perdas rapido.
func newRTO(initial time.Duration) *rtoEstimator {
	if initial <= 0 {
		initial = time.Second
	}
	floor := rtoFloorHi
	if initial < floor {
		floor = initial
	}
	return &rtoEstimator{initial: initial, floor: floor, ceil: rtoCeil}
}

func (r *rtoEstimator) Sample(rtt time.Duration) {
	if rtt < clockG {
		rtt = clockG
	}
	if !r.hasSample {
		r.srtt = rtt
		r.rttvar = rtt / 2
		r.hasSample = true
		return
	}
	diff := r.srtt - rtt
	if diff < 0 {
		diff = -diff
	}
	r.rttvar = (3*r.rttvar + diff) / 4
	r.srtt = (7*r.srtt + rtt) / 8
}

func (r *rtoEstimator) Base() time.Duration {
	if !r.hasSample {
		return r.clamp(r.initial)
	}
	v := r.srtt + maxDuration(clockG, 4*r.rttvar)
	return r.clamp(v)
}

func (r *rtoEstimator) Backoff(retries int) time.Duration {
	d := r.Base()
	for i := 0; i < retries && d < r.ceil; i++ {
		d *= 2
	}
	return r.clamp(d)
}

func (r *rtoEstimator) clamp(d time.Duration) time.Duration {
	if d < r.floor {
		return r.floor
	}
	if d > r.ceil {
		return r.ceil
	}
	return d
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
