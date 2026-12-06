# Experimentos de desempenho

O [artigo SBC](../../article/main.pdf) reúne os métodos, resultados e prints.

- `metricas-consolidadas.csv` reúne RTT, throughput ofertado, goodput, taxa de perda, retransmissões e SHA-256 dos quatro downloads de 80 MiB. Os CSVs individuais preservam a saída do cliente.
- `graficos.png` reúne os gráficos. Os prints do Wireshark ficam na pasta `article/`.
- `sigma-loopback.pcapng` contém o tráfego Sigma filtrado da captura direta. O arquivo `sigma.lua` pode ser carregado no Wireshark para decodificar os campos Sigma nas portas do experimento.
- `testes.txt` registra a suíte executada na cópia de laboratório. `verificacao-sha256.txt` registra os hashes do original e dos quatro downloads.

A Mini-CDN foi demonstrada com duas instâncias no mesmo PC. A validação em duas máquinas distintas permanece pendente.
