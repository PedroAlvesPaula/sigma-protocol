package transport

import "time"

// rtoEstimator estima o RTO (Retransmission TimeOut) a partir das amostras de
// RTT, no espírito da RFC 6298.
//
//	SRTT   = média móvel do RTT (7/8 do antigo + 1/8 da nova amostra)
//	RTTVAR = variação do RTT (3/4 da antiga + 1/4 de |SRTT − amostra|)
//	RTO    = SRTT + max(G, 4·RTTVAR), limitado a [floor, ceil]
//
// G é a granularidade do relógio. O backoff exponencial (dobrar o RTO a cada
// retransmissão do mesmo bloco) não fica aqui: é aplicado pelo emissor em
// backoff, usando o número de retransmissões do bloco. Assim o RTO "volta ao
// valor calculado" assim que chega uma amostra válida (regra de Karn: o
// emissor só chama Sample para blocos nunca retransmitidos).
type rtoEstimator struct {
	srtt, rttvar time.Duration
	hasSample    bool

	initial time.Duration // RTO antes da primeira amostra
	floor   time.Duration // piso
	ceil    time.Duration // teto
}

const (
	rtoCeil    = 5 * time.Second
	rtoFloorHi = 200 * time.Millisecond // piso de produção (RFC 6298 §2.4)
	clockG     = time.Millisecond       // granularidade do relógio
)

// newRTO cria um estimador com RTO inicial. O piso é 200 ms (recomendação da
// RFC 6298), exceto quando o RTO inicial configurado é menor — caso dos testes,
// que pedem recuperação rápida —, situação em que o piso acompanha o inicial.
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

// Sample incorpora uma amostra de RTT (de um bloco nunca retransmitido).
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

// Base é o RTO atual, sem backoff.
func (r *rtoEstimator) Base() time.Duration {
	if !r.hasSample {
		return r.clamp(r.initial)
	}
	v := r.srtt + maxDuration(clockG, 4*r.rttvar)
	return r.clamp(v)
}

// Backoff aplica o recuo exponencial ao RTO base para um bloco já
// retransmitido retries vezes (1 = primeira retransmissão): dobra o RTO a cada
// tentativa, respeitando o teto.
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
