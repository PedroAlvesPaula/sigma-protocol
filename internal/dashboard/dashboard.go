// Package dashboard mostra por HTTP as metricas ao vivo das transferencias.
//
// O transporte empurra amostras (Snapshot) por um hook e a pagina faz polling
// em /api/stats. Polling em vez de websocket/SSE porque e uma pagina so, com
// atualizacao a cada 500 ms, e assim nao precisa de dependencia nenhuma. O
// HTML e embutido no binario para funcionar offline.
package dashboard

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/transport"
)

//go:embed index.html
var assets embed.FS

const maxHistory = 20

type Dashboard struct {
	role string // so para exibicao

	mu      sync.Mutex
	active  map[uint64]transport.Snapshot // por Transfer ID
	last    transport.Snapshot            // mantida para a pagina nao esvaziar quando a transferencia acaba
	hasLast bool
	history []transport.Snapshot // mais recentes no fim
}

func New(role string) *Dashboard {
	return &Dashboard{role: role, active: map[uint64]transport.Snapshot{}}
}

// name e transfer vem da aplicacao: o transporte nao conhece o nome do
// arquivo e o Snapshot dele nao carrega IDs.
func (d *Dashboard) Hook(name string, transfer uint64) func(transport.Snapshot) {
	return func(s transport.Snapshot) {
		s.File = name
		s.Transfer = transfer
		s.UpdatedAt = time.Now()
		d.mu.Lock()
		d.last, d.hasLast = s, true
		if s.Finished {
			delete(d.active, transfer)
			d.history = append(d.history, s)
			if len(d.history) > maxHistory {
				d.history = d.history[len(d.history)-maxHistory:]
			}
		} else {
			d.active[transfer] = s
		}
		d.mu.Unlock()
	}
}

// Devolve o endereco efetivo porque com porta 0 so da para saber depois do
// Listen.
func (d *Dashboard) Serve(ctx context.Context, addr string) (string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/stats", d.handleStats)
	mux.Handle("/", http.FileServer(http.FS(assets)))

	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		srv.Shutdown(shutCtx)
	}()
	return ln.Addr().String(), nil
}

// Duracoes ja em ms e percentuais ja calculados, para o JavaScript so exibir.
type snapView struct {
	Role        string  `json:"role"`
	File        string  `json:"file"`
	Transfer    string  `json:"transfer"`
	Blocks      uint32  `json:"blocks"`
	Done        uint32  `json:"done"`
	Bytes       int64   `json:"bytes"`
	ProgressPct float64 `json:"progress_pct"`
	ElapsedS    float64 `json:"elapsed_s"`
	Throughput  float64 `json:"throughput_mbps"`

	Window     uint32 `json:"window"`
	PeerWindow uint32 `json:"peer_window"`
	Inflight   uint32 `json:"inflight"`

	DataSent        uint64  `json:"data_sent"`
	Retransmissions uint64  `json:"retransmissions"`
	RetransPct      float64 `json:"retrans_pct"`
	AcksReceived    uint64  `json:"acks_received"`
	DataReceived    uint64  `json:"data_received"`
	Duplicates      uint64  `json:"duplicates"`
	OutOfWindow     uint64  `json:"out_of_window"`
	Corrupt         uint64  `json:"corrupt"`

	RTTAvgMs   float64 `json:"rtt_avg_ms"`
	RTTMinMs   float64 `json:"rtt_min_ms"`
	RTTMaxMs   float64 `json:"rtt_max_ms"`
	RTTSamples uint64  `json:"rtt_samples"`

	Finished bool  `json:"finished"`
	AgeMs    int64 `json:"age_ms"`
}

func toView(s transport.Snapshot) snapView {
	v := snapView{
		Role: s.Role, File: s.File, Transfer: fmt.Sprintf("%016x", s.Transfer),
		Blocks: s.Blocks, Done: s.Done, Bytes: s.Bytes,
		ElapsedS: s.Elapsed.Seconds(), Throughput: s.ThroughputMbps,
		Window: s.Window, PeerWindow: s.PeerWindow, Inflight: s.Inflight,
		DataSent: s.DataSent, Retransmissions: s.Retransmissions, AcksReceived: s.AcksReceived,
		DataReceived: s.DataReceived, Duplicates: s.Duplicates,
		OutOfWindow: s.OutOfWindow, Corrupt: s.Corrupt,
		RTTAvgMs: ms(s.RTTAvg), RTTMinMs: ms(s.RTTMin), RTTMaxMs: ms(s.RTTMax),
		RTTSamples: s.RTTSamples, Finished: s.Finished,
	}
	if s.Blocks > 0 {
		v.ProgressPct = float64(s.Done) * 100 / float64(s.Blocks)
	} else {
		v.ProgressPct = 100
	}
	if s.DataSent > 0 {
		v.RetransPct = float64(s.Retransmissions) * 100 / float64(s.DataSent)
	}
	if !s.UpdatedAt.IsZero() {
		v.AgeMs = time.Since(s.UpdatedAt).Milliseconds()
	}
	return v
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func (d *Dashboard) handleStats(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	var current []snapView
	for _, s := range d.active {
		current = append(current, toView(s))
	}
	// Sem transferencia ativa, mostra a ultima amostra conhecida.
	if len(current) == 0 && d.hasLast {
		current = append(current, toView(d.last))
	}
	history := make([]snapView, 0, len(d.history))
	for i := len(d.history) - 1; i >= 0; i-- {
		history = append(history, toView(d.history[i]))
	}
	role := d.role
	d.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{
		"role":    role,
		"now":     time.Now().Format(time.RFC3339),
		"current": current,
		"history": history,
	})
}
