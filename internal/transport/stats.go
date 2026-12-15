package transport

import "time"

// Uma struct so para os dois papeis, cada um preenchendo o que consegue
// observar: so o emissor sabe RTT e retransmissoes, so o receptor ve
// duplicatas e blocos fora da janela.
type Stats struct {
	Blocks uint32 // total de blocos do arquivo
	Bytes  int64  // bytes uteis do arquivo

	// Emissor.
	DataSent        uint64 // inclui retransmissoes
	Retransmissions uint64 // subconjunto de DataSent
	AcksReceived    uint64 // ACKs validos

	// Receptor.
	DataReceived uint64 // DATA novos (gravados ou no buffer)
	Duplicates   uint64 // DATA repetidos
	OutOfWindow  uint64 // descartados sem ACK

	// Ambos.
	Corrupt uint64 // datagramas rejeitados por wire.Decode

	// Zero quando nao houve amostra (ex.: todos os blocos retransmitidos).
	RTTMin     time.Duration
	RTTAvg     time.Duration
	RTTMax     time.Duration
	RTTSamples uint64

	Duration time.Duration // ate o FIN_ACK
}

// Estado ao vivo para o dashboard. Separado de Stats porque inclui coisas que
// so fazem sentido durante a transferencia (janela, em transito). File,
// Transfer e UpdatedAt ficam a cargo da aplicacao: o transporte nao conhece
// o nome do arquivo.
type Snapshot struct {
	Role     string // "emissor" ou "receptor"
	File     string
	Transfer uint64

	Blocks uint32
	Bytes  int64
	Done   uint32 // prefixo contiguo concluido (sendBase / rcvBase)

	Elapsed        time.Duration
	ThroughputMbps float64 // Mbit/s

	Window     uint32 // emissor: janela efetiva atual; receptor: janela anunciada
	PeerWindow uint32 // emissor: ultima janela anunciada pelo par
	Inflight   uint32 // emissor: blocos enviados ainda sem ACK

	DataSent        uint64 // emissor
	Retransmissions uint64 // emissor
	AcksReceived    uint64 // emissor
	DataReceived    uint64 // receptor
	Duplicates      uint64 // receptor
	OutOfWindow     uint64 // receptor
	Corrupt         uint64 // receptor

	RTTAvg, RTTMin, RTTMax time.Duration
	RTTSamples             uint64

	Finished  bool // so na ultima amostra
	UpdatedAt time.Time
}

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
