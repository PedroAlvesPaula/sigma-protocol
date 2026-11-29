package transport

import "time"

// Stats resume uma transferência (seção 5 do enunciado: RTT, throughput, taxa
// de perda e retransmissões). Os campos são preenchidos conforme o papel: o
// emissor preenche DataSent/Retransmissions/Acks/RTT; o receptor preenche
// DataReceived/Duplicates/OutOfWindow. Corrupt é contado pelos dois.
type Stats struct {
	Blocks uint32 // total de blocos do arquivo
	Bytes  int64  // bytes úteis do arquivo

	// Emissor.
	DataSent        uint64 // DATA enviados, incluindo retransmissões
	Retransmissions uint64 // DATA reenviados (subconjunto de DataSent)
	AcksReceived    uint64 // ACKs válidos recebidos

	// Receptor.
	DataReceived uint64 // DATA novos (gravados ou guardados no buffer)
	Duplicates   uint64 // DATA repetidos (já gravados ou já no buffer)
	OutOfWindow  uint64 // DATA fora da janela de recepção (descartados sem ACK)

	// Ambos.
	Corrupt uint64 // datagramas rejeitados por wire.Decode

	// RTT amostrado pelo emissor (regra de Karn: só blocos nunca
	// retransmitidos). Zero quando não houve amostra.
	RTTMin     time.Duration
	RTTAvg     time.Duration
	RTTMax     time.Duration
	RTTSamples uint64

	Duration time.Duration // do início da transferência ao FIN_ACK
}

// rttAccumulator acumula amostras de RTT para o Stats.
type rttAccumulator struct {
	min, max, sum time.Duration
	n             uint64
}

func (a *rttAccumulator) add(rtt time.Duration) {
	if a.n == 0 || rtt < a.min {
		a.min = rtt
	}
	if rtt > a.max {
		a.max = rtt
	}
	a.sum += rtt
	a.n++
}

func (a *rttAccumulator) fill(st *Stats) {
	st.RTTSamples = a.n
	if a.n == 0 {
		return
	}
	st.RTTMin = a.min
	st.RTTMax = a.max
	st.RTTAvg = a.sum / time.Duration(a.n)
}
