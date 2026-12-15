// Uso:
//
//	SIGMA_PASSWORD=segredo sigma-server -bind :9000 -dir ./shared
//
// A senha vem de variavel de ambiente e nao de flag para nao aparecer em
// `ps` nem no historico do shell.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/PedroAlvesPaula/sigma-protocol/internal/dashboard"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/files"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/server"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/transport"
	"github.com/PedroAlvesPaula/sigma-protocol/internal/xfer"
)

func main() {
	bind := flag.String("bind", "127.0.0.1:9000", "endereco UDP do servidor (use :9000 para todas as interfaces)")
	dir := flag.String("dir", "./shared", "diretorio de arquivos compartilhados (recebe tambem os uploads)")
	window := flag.Int("window", xfer.DefaultConfig.Window, "janela de transmissao em blocos")
	rto := flag.Duration("rto", xfer.DefaultConfig.RTO, "timeout de retransmissao")
	debug := flag.Bool("v", false, "log detalhado")
	dash := flag.String("dashboard", "", "endereco HTTP do dashboard web (ex.: :8080); vazio desliga")
	// Simulacao na propria aplicacao, para testar onde nao ha tc netem.
	loss := flag.Float64("sim-loss", 0, "simulacao: probabilidade de descartar cada datagrama enviado (0 a 1)")
	delay := flag.Duration("sim-delay", 0, "simulacao: atraso adicionado a cada datagrama enviado")
	flag.Parse()

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	if err := run(log, *bind, *dir, *window, *rto, *loss, *delay, *dash); err != nil {
		log.Error("encerrando", "erro", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, bind, dir string, window int, rto time.Duration, loss float64, delay time.Duration, dashAddr string) error {
	password := os.Getenv("SIGMA_PASSWORD")
	if password == "" {
		return fmt.Errorf("defina a senha em SIGMA_PASSWORD")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	cat, err := files.OpenCatalog(dir)
	if err != nil {
		return err
	}
	defer cat.Close()

	addr, err := net.ResolveUDPAddr("udp", bind)
	if err != nil {
		return err
	}
	udp, err := net.ListenUDP("udp", addr)
	if err != nil {
		return err
	}
	// Com janela grande os datagramas chegam em rajada e o buffer padrao do
	// kernel descartaria parte deles antes do Serve ler.
	udp.SetReadBuffer(8 << 20)
	udp.SetWriteBuffer(8 << 20)

	var conn transport.PacketConn = udp
	if loss > 0 || delay > 0 {
		lc, err := transport.NewLossyConn(udp, transport.LossyConfig{
			Seed: uint64(time.Now().UnixNano()),
			Send: transport.Impairment{Loss: loss, Delay: delay},
		})
		if err != nil {
			return err
		}
		conn = lc
		log.Warn("simulacao de rede ativa", "perda", loss, "atraso", delay)
	}
	defer conn.Close()

	cfg := server.Config{
		Catalog:  cat,
		Password: password,
		Xfer:     xfer.Config{Window: window, RTO: rto},
		Logger:   log,
	}
	var dash *dashboard.Dashboard
	if dashAddr != "" {
		dash = dashboard.New("servidor")
		cfg.Progress = dash.Hook
	}
	srv, err := server.New(conn, cfg)
	if err != nil {
		return err
	}
	log.Info("calculando SHA-256 dos arquivos", "diretorio", dir)
	if err := srv.WarmHashes(); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if dash != nil {
		addr, err := dash.Serve(ctx, dashAddr)
		if err != nil {
			return fmt.Errorf("dashboard: %w", err)
		}
		log.Info("dashboard web no ar", "url", "http://"+httpHost(addr))
	}
	log.Info("servidor no ar", "endereco", udp.LocalAddr().String(), "janela", window)
	return srv.Serve(ctx)
}

// Endereco "qualquer interface" (vazio, 0.0.0.0, ::) nao abre no navegador.
func httpHost(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}
