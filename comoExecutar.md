# Como executar e testar

Guia sequencial para compilar, rodar os testes automatizados e demonstrar o
transporte confiável (Selective Repeat) do Sigma Protocol. Siga os blocos na
ordem; cada um é independente e copiável. Todos os comandos rodam a partir da
raiz do projeto.

> **Ambiente.** O `go`, o LaTeX e as ferramentas de rede vêm do Nix. Use
> `nix develop path:. -c <comando>` para rodar qualquer coisa com o ambiente
> certo, **sem** precisar entrar num shell. Para abrir um shell interativo
> (zsh) com tudo no PATH: `nix develop path:.`.

---

## 1. Compilar

```sh
# Compila todos os pacotes (biblioteca)
nix develop path:. -c go build ./...

# Compila os executáveis em bin/
nix develop path:. -c go build -o bin/ ./cmd/...
```

Resultado esperado: sem saída (sucesso) e dois binários em `bin/`:
`sigma-server` e `sigma-client`.

---

## 2. Testes automatizados

Rode na ordem. Todos devem passar sem erros.

```sh
# 2.1 Suíte completa (unidade + integração ponta a ponta)
nix develop path:. -c go test ./...

# 2.2 Detector de condições de corrida (precisa de cgo/gcc; o Nix fornece)
nix develop path:. -c go test -race ./internal/transport/ ./internal/server/

# 2.3 Análise estática
nix develop path:. -c go vet ./...
nix develop path:. -c staticcheck ./...

# 2.4 Fuzzing do decodificador do cabeçalho (1 minuto; sem pânico = ok)
nix develop path:. -c go test -run='^$' -fuzz=FuzzDecode -fuzztime=60s ./internal/wire/
```

### O que cada teste prova (mapeado ao enunciado)

| Teste | Pacote | Garante |
| ----- | ------ | ------- |
| `TestGoldenVector`, `TestRoundTrip`, `FuzzDecode` | `internal/wire` | cabeçalho próprio de 44 B, CRC32C, rejeição de entradas inválidas |
| `TestRTO*` | `internal/transport` | RTO adaptativo (RFC 6298), piso/teto, backoff |
| `TestReceiverReorder` | `internal/transport` | **entrega em ordem**: blocos embaralhados → arquivo idêntico |
| `TestReceiverDuplicate` | `internal/transport` | duplicata gera novo ACK e não é gravada duas vezes |
| `TestReceiverOutOfWindow` | `internal/transport` | bloco fora da janela é descartado e contado |
| `TestSenderSelectiveRetransmit` | `internal/transport` | **só o bloco perdido** é retransmitido (Selective Repeat) |
| `TestSenderAckLossRecovery` | `internal/transport` | perda de ACK é recuperada |
| `TestWindowSpeedup` | `internal/transport` | **janela deslizante**: W=64 ≥5× mais rápido que W=1 |
| `TestFullFlow` (com 5% perda, duplicação, corrupção, reordenação) | `internal/server` | transferência confiável ponta a ponta, hashes iguais |

---

## 3. Demonstração real por UDP (um servidor)

Terminal único; o servidor roda em segundo plano. A senha vem do ambiente
(`SIGMA_PASSWORD`), nunca de flag.

```sh
# 3.1 Prepara um diretório compartilhado e um arquivo de teste (fora do Git)
mkdir -p shared downloads
head -c 2000000 /dev/urandom > shared/teste.bin

# 3.2 Sobe o servidor em 127.0.0.1:9000
export SIGMA_PASSWORD=segredo
bin/sigma-server -bind 127.0.0.1:9000 -dir shared &
SRV=$!

# 3.3 Lista os arquivos (autentica por senha)
bin/sigma-client -servers 127.0.0.1:9000 list

# 3.4 Download: mostra sha256 original e recebido + goodput
bin/sigma-client -servers 127.0.0.1:9000 -o downloads get teste.bin

# 3.5 Confere que os hashes batem
sha256sum shared/teste.bin downloads/teste.bin

# 3.6 Upload: envia um arquivo local para o servidor
head -c 500000 /dev/urandom > downloads/envio.bin
bin/sigma-client -servers 127.0.0.1:9000 put downloads/envio.bin
sha256sum downloads/envio.bin shared/envio.bin

# 3.7 Encerra o servidor
kill $SRV
```

Esperado: `integridade: OK (hashes iguais)` nos dois lados, `retransmissões: 0`
em loopback sem perda e goodput na casa das centenas de Mbit/s (a janela
deslizante mantém dezenas de blocos em trânsito).

---

## 4. Demonstração com perda (retransmissão visível)

`-sim-loss` descarta uma fração dos datagramas **enviados** por cada lado, sem
precisar de `tc netem`. Aplicado nos dois lados, derruba DATA e ACK.

```sh
export SIGMA_PASSWORD=segredo
# Servidor com 5% de perda no envio de DATA
bin/sigma-server -bind 127.0.0.1:9000 -dir shared -sim-loss 0.05 -rto 50ms &
SRV=$!
sleep 1

# Cliente com 5% de perda no envio de ACK; grava métricas no CSV
bin/sigma-client -servers 127.0.0.1:9000 -sim-loss 0.05 -rto 50ms \
  -o downloads -csv downloads/metricas.csv get teste.bin

sha256sum shared/teste.bin downloads/teste.bin   # continuam iguais
kill $SRV
```

Esperado: hash idêntico mesmo com perda; o resumo mostra `duplicados` > 0 e o
log do servidor mostra `retransmissões` > 0 — só os blocos perdidos.

> **Por que `-rto 50ms` aqui?** O RTO adaptativo tem piso de **200 ms**
> (RFC 6298). Em loopback o RTT real é ~0, então o piso domina e a recuperação
> de cada perda custa 200 ms (uma transferência pequena pode levar ~1 min).
> Baixar o piso com `-rto 50ms` acelera a demonstração. **Nos experimentos
> reais** (RTT de 100–400 ms via `tc netem`) o piso é irrelevante e o RTO se
> adapta ao RTT medido — ali use o `-rto` padrão.

Alternativa sem baixar o RTO: adicione RTT artificial com `-sim-delay` nos dois
lados (ex.: `-sim-delay 50ms`, RTT ≈ 100 ms) para reproduzir um cenário do
enunciado inteiramente na aplicação.

---

## 5. Comparação de janela (desempenho)

A janela deslizante é o ganho central sobre Stop-and-Wait. Compare `-window 1`
(linha de base) com `-window 32` usando RTT artificial (`-sim-delay 10ms` nos
dois lados ⇒ RTT ≈ 20 ms). Use um arquivo pequeno: com janela 1 cada bloco
custa um RTT, então um arquivo grande demoraria minutos.

```sh
export SIGMA_PASSWORD=segredo
head -c 200000 /dev/urandom > shared/pequeno.bin   # ~173 blocos
bin/sigma-server -bind 127.0.0.1:9000 -dir shared -sim-delay 10ms &
SRV=$!
sleep 1

echo "== janela 1 (Stop-and-Wait) =="
bin/sigma-client -servers 127.0.0.1:9000 -sim-delay 10ms -window 1 \
  -o downloads get pequeno.bin | grep -E 'duração|goodput'

echo "== janela 32 =="
bin/sigma-client -servers 127.0.0.1:9000 -sim-delay 10ms -window 32 \
  -o downloads get pequeno.bin | grep -E 'duração|goodput'

kill $SRV
```

Esperado: `-window 1` leva ~3,5 s (um RTT por bloco) e `-window 32` termina em
fração disso — a janela deslizante mantém dezenas de blocos em trânsito por RTT.

---

## 6. Teste de 80 MiB (arquivo grande do enunciado)

```sh
export SIGMA_PASSWORD=segredo
head -c 83886080 /dev/urandom > shared/grande.bin   # 80 MiB, fora do Git
bin/sigma-server -bind 127.0.0.1:9000 -dir shared &
SRV=$!
sleep 1
bin/sigma-client -servers 127.0.0.1:9000 -o downloads get grande.bin
sha256sum shared/grande.bin downloads/grande.bin
kill $SRV
```

Esperado: hashes idênticos; em loopback conclui em ~1–2 s.

---

## 7. Mini-CDN (dois servidores, seleção por RTT)

Para demonstrar a escolha automática de servidor, suba duas instâncias (em
produção, máquinas diferentes; localmente, portas diferentes com atrasos
distintos para diferenciar o RTT):

```sh
export SIGMA_PASSWORD=segredo
bin/sigma-server -bind 127.0.0.1:9000 -dir shared -sim-delay 5ms  &  S1=$!
bin/sigma-server -bind 127.0.0.1:9001 -dir shared -sim-delay 40ms &  S2=$!
sleep 1

# Mede o RTT de cada servidor e escolhe o mais rápido
bin/sigma-client -servers 127.0.0.1:9000,127.0.0.1:9001 probe

# Download usando a escolha automática
bin/sigma-client -servers 127.0.0.1:9000,127.0.0.1:9001 -o downloads get teste.bin

# Força um servidor específico (comparação manual)
bin/sigma-client -server 127.0.0.1:9001 -o downloads get teste.bin

kill $S1 $S2
```

---

## 8. Métricas em CSV

Qualquer `get`/`put` com `-csv <arquivo>` acrescenta uma linha com as métricas
da seção 5 do enunciado (RTT, goodput, retransmissões, perdas):

```sh
bin/sigma-client -servers 127.0.0.1:9000 -csv downloads/metricas.csv -o downloads get teste.bin
cat downloads/metricas.csv
```

Colunas: `timestamp, op, server, file, bytes, blocks, duration_s, elapsed_s,
goodput_mbps, data_sent, retransmissions, data_received, duplicates, corrupt,
rtt_avg_ms, rtt_min_ms, rtt_max_ms, rtt_samples, sha256_original,
sha256_received, status`.

---

## 9. Captura no Wireshark (opcional, item 7 do enunciado)

```sh
# Captura o tráfego UDP da porta do servidor
nix develop path:. -c sudo tshark -i lo -f "udp port 9000" -w downloads/captura.pcapng
```

Abra `downloads/captura.pcapng` no Wireshark. Os bytes do Sigma começam logo após os 8 B
do cabeçalho UDP; confira os offsets do cabeçalho (Magic `53 47 4D 41`, Type,
Sequence, ACK, Receive Window) com o vetor de bytes de `docs/protocolo.md` §6.
Dá para ver DATA, ACK, retransmissões (mesmo `Sequence` repetido) e FIN/FIN_ACK.

---

## 10. Onde está cada peça

| Arquivo | Responsabilidade |
| ------- | ---------------- |
| `internal/wire/` | cabeçalho de 44 B, codec, CRC32C, validação |
| `internal/transport/rto.go` | estimador de RTO (SRTT/RTTVAR, piso/teto, backoff) |
| `internal/transport/sender.go` | emissor Selective Repeat (janela deslizante, retransmissão seletiva) |
| `internal/transport/receiver.go` | receptor com buffer de reordenação e janela anunciada |
| `internal/transport/lossy.go` | simulador de perda/duplicação/corrupção/atraso |
| `internal/xfer/` | fronteira fina entre aplicação e transporte (`Send`/`Receive`) |
| `internal/{server,client}/` | GET/PUT/LIST, autenticação, mini-CDN |

Especificação do formato: `docs/protocolo.md`. Plano e passos:
`docs/plano-de-implementacao.md`, `docs/passos.md`. Integração:
`docs/integracao.md`.
