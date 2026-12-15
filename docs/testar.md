# Como rodar e testar o Sigma Protocol

Guia completo para compilar, executar e testar o protocolo de transferência
confiável de arquivos sobre UDP, usando os atalhos do `Makefile`. Cobre desde o
básico (subir servidor e cliente) até os experimentos de desempenho, a mini-CDN,
o dashboard, as capturas no Wireshark e a suíte de testes automatizados.

Documentos relacionados: [especificação do protocolo](protocolo.md) ·
[fluxo da aplicação](aplicacao.md) · [dashboard web](dashboard.md) ·
[deploy na nuvem](../deploy/gcp/README.md) · [experimentos](experimentos/README.md).

> Todos os comandos usam o `make` da raiz do projeto. Rode `make help` para ver a
> lista completa de alvos. Para ver exatamente o que um alvo executa, sem rodar,
> use `make -n <alvo>`.

---

## 1. Pré-requisitos e build

O `go` vem do ambiente Nix (não está no PATH por padrão); o `make` já chama o Nix
para compilar. Só é preciso ter o `nix` disponível.

```sh
make build        # compila bin/sigma-server e bin/sigma-client
make test-file    # cria shared/teste.bin (80 MiB) se ainda não existir
```

Para abrir um shell com todas as ferramentas (go, tc, wireshark-cli, latex):

```sh
nix develop path:.
```

---

## 2. Parâmetros do `make`

Todos os alvos aceitam parâmetros na forma `VAR=valor`. Os mais usados:

| Variável | Padrão | Função |
| --- | --- | --- |
| `PASSWORD` | `segredo` | senha (exportada como `SIGMA_PASSWORD`) |
| `BIND` | `127.0.0.1:9000` | endereço de escuta do servidor (`:9000` = todas as interfaces) |
| `SERVER` | `127.0.0.1:9000` | servidor usado pelo cliente (um só) |
| `SERVERS` | `127.0.0.1:9000` | lista de servidores do `probe` (mini-CDN) |
| `DIR` | `shared` | diretório de arquivos do servidor |
| `OUT` | `downloads` | diretório de destino dos downloads |
| `FILE` | `teste.bin` | nome do arquivo (download/geração) |
| `SRC` | `shared/teste.bin` | caminho do arquivo a enviar (upload) |
| `WINDOW` | `1024` | janela de transmissão em blocos |
| `DASH` | `:8080` | endereço do dashboard (vazio desliga) |
| `SIZE` | `83886080` | tamanho do arquivo de teste (80 MiB) |
| `RTO` / `LOSS` / `DELAY` | (vazio) | timeout de retransmissão / simulação de perda / de atraso |
| `CLOUD` | `136.66.39.190` | IP do servidor na nuvem |

Exemplos: `make downloadFile FILE=foto.png`, `make server BIND=:9000 WINDOW=512`,
`make probe SERVERS=1.2.3.4:9000,127.0.0.1:9000`.

> **Senha:** vem de `SIGMA_PASSWORD` (nunca de flag, para não vazar em `ps`). O
> `make` exporta `PASSWORD` para `SIGMA_PASSWORD` automaticamente; use a mesma nos
> dois lados.

---

## 3. Teste básico (um servidor, loopback)

**Terminal 1** — sobe o servidor (compila, cria o arquivo de teste e inicia; o
dashboard fica em `http://localhost:8080`):

```sh
make init
```

**Terminal 2** — cliente:

```sh
make list                      # lista os arquivos do servidor
make downloadFile FILE=teste.bin   # baixa; imprime sha256 original e recebido
make sendFile SRC=caminho/arquivo.ext   # envia um arquivo para o servidor
```

O que observar no **download/upload**:

- `sha256 original` e `sha256 recebido` — devem ser **iguais** (integridade).
- `goodput` (Mbit/s), `duracao`, `DATA recebidos/enviados`, `duplicados`,
  `corrompidos`, `RTT` e `retransmissoes`.
- Mensagem final `integridade: OK (hashes iguais)`.

> `make downloadFile` apaga o destino anterior antes de baixar, então pode rodar
> várias vezes. `make sendFile` sem `SRC` tenta enviar `shared/teste.bin`; se esse
> nome já existir no servidor, dá o erro `EXISTS` (veja §4) — envie um arquivo de
> nome diferente, ex.: `make sendFile SRC=/caminho/novo.pdf`.

Ao terminar, encerre o servidor com `Ctrl-C` ou, de outro terminal, `make stop`.

---

## 4. Autenticação e tratamento de erros

Com um servidor rodando (`make init`), provoque cada caso:

| Teste | Como provocar | Resultado esperado |
| --- | --- | --- |
| Senha incorreta | `make list PASSWORD=errada` | `erro: senha incorreta` (`AUTH_FAILED`) |
| Arquivo inexistente | `make downloadFile FILE=naoexiste.bin` | `arquivo nao encontrado no servidor` (`NOT_FOUND`) |
| Upload de nome já existente | `make sendFile SRC=shared/teste.bin` | `já existe um arquivo com esse nome` (`EXISTS`) |
| Perdas na rede | `make downloadFile LOSS=0.05` | pacotes perdidos são recuperados por retransmissão (veja `duplicados`/`retransmissoes`); conclui com integridade OK |
| Servidor fora do ar | `make stop` e então `make list` | `servidor nao responde` após as retransmissões |
| Dados corrompidos | datagrama com bit alterado (coberto pelo `make fuzz` e pelos testes de `wire`) | rejeitado pelo CRC32C e descartado; recuperado por retransmissão |
| Hash divergente | adulterar o arquivo durante um upload (manual) | servidor responde `HASH_MISMATCH` e descarta o temporário |

A integridade é sempre verificada: o receptor grava em arquivo temporário e só
publica (rename) depois que o SHA-256 recebido bate com o do META.

---

## 5. Integridade (SHA-256)

O cliente imprime o hash original e o recebido. Para conferir manualmente:

```sh
sha256sum shared/teste.bin         # original (no servidor)
sha256sum downloads/teste.bin      # recebido (no cliente)
# devem ser idênticos
```

O servidor também registra o SHA-256 de cada arquivo no log ao iniciar
(`arquivo disponivel ... sha256=...`).

---

## 6. Cenários de desempenho (seção 5 do enunciado)

Cada cenário é autocontido: o alvo sobe o servidor, roda o download de 80 MiB e
grava as métricas em `results/cN.csv`. A perda e o atraso são simulados na
própria aplicação (não precisa de `tc netem`).

```sh
make scenario1    # C1: RTT 25 ms,  0% perda
make scenario2    # C2: RTT 100 ms, 0% perda
make scenario3    # C3: RTT 100 ms, 5% perda
make scenario4    # C4: RTT 400 ms, 5% perda
make perf         # roda os 4 em sequência
```

Para um teste rápido, reduza o arquivo: `make scenario3 SIZE=8388608` (8 MiB).
Para gravar direto nos CSVs oficiais do relatório:
`make perf RESULTS=docs/experimentos`.

> **Atenção:** C3 e C4 (5% de perda) levam **vários minutos cada** com 80 MiB.

As métricas pedidas (RTT, throughput, taxa de perda e retransmissões) estão nas
colunas dos CSVs (`rtt_avg_ms`, `goodput_mbps`, `retransmissions`, `duplicates`,
`corrupt`). Os gráficos e a consolidação ficam em
[`docs/experimentos/`](experimentos/README.md).

**Janela deslizante vs. Stop-and-Wait:** o Sigma usa Selective Repeat. Para
evidenciar o ganho, compare janela 1 (equivale a stop-and-wait) com 1024 no mesmo
cenário:

```sh
make window-compare   # gera results/sw.csv (janela 1) e results/sr.csv (janela 1024)
```

> Simulação equivalente no SO (Linux, mais realista):
> `sudo tc qdisc add dev <iface> root netem delay 50ms loss 5%` e
> `sudo tc qdisc del dev <iface> root` para remover.

---

## 7. Mini-CDN (seleção automática de servidor por RTT)

O enunciado pede **duas instâncias em máquinas diferentes**; o cliente mede o RTT
de cada uma e escolhe a de menor atraso.

### 7.1 Duas instâncias locais (rápido, para validar o mecanismo)

Sobe dois servidores locais (porta 9000 "perto" e 9001 com +40 ms de atraso),
roda o `probe` e deixa ambos no ar:

```sh
make mini-cdn      # deve escolher a instância da porta 9000
```

### 7.2 Local + nuvem (máquinas diferentes de verdade — recomendado)

Basta **1 VM na nuvem**; a segunda instância roda no seu PC. O RTT local (~ms)
vs. nuvem (dezenas/centenas de ms) diferencia os servidores naturalmente. O
deploy automatizado para o Google Cloud (Always Free) está em
[`deploy/gcp/`](../deploy/gcp/README.md); o alvo `make deploy` reenvia o servidor
para a VM.

Com a VM no ar, suba um servidor local (terminal 1) e rode os alvos de nuvem
(terminal 2):

```sh
# terminal 1 — servidor local (mesmo arquivo da nuvem)
make server DIR=shared

# terminal 2 — compara e baixa
make cloud-probe                 # mede RTT local vs. nuvem e mostra a escolha
make cloud-download              # baixa direto da nuvem (para medir o impacto)
make downloadFile                # baixa do local (escolha automática)
```

Respostas que o relatório pede (seção 6): **qual servidor foi escolhido** (o de
menor RTT mediano no `probe`), **qual o impacto no desempenho** (compare
duração/goodput do download local vs. nuvem) e **relação com CDNs** (o cliente
escolhe o destino mais próximo por RTT medido ativamente, como uma CDN direciona
ao edge mais próximo; CDNs reais também usam DNS/anycast, carga, capacidade e
localização de conteúdo — ver [aplicacao.md](aplicacao.md)).

---

## 8. Dashboard web

Mostra ao vivo RTT, throughput, perdas, retransmissões e **janela atual**. Já vem
ligado em `make init`/`make server` (variável `DASH`, padrão `:8080`):

```sh
make server              # dashboard em http://localhost:8080
# em outro terminal, dispare um download e acompanhe a página:
make downloadFile
```

No download, o emissor (servidor) é quem mostra as cinco métricas. Para desligar
o dashboard: `make server DASH=`. Detalhes por papel: [dashboard.md](dashboard.md).

---

## 9. Capturas no Wireshark (evidências do relatório)

Capture na interface usada (`lo` para loopback; `eth0`/`wlan0` ou a interface
pública em testes remotos). Filtro para ver só o Sigma:

```
udp.port == 9000
```

Para decodificar os campos do cabeçalho Sigma, carregue o dissector
[`docs/experimentos/sigma.lua`](experimentos/sigma.lua) no Wireshark
(*Analyze → Reload Lua Plugins*).

Evidências a capturar:

- **Seleção de servidor:** rode `make mini-cdn` e capture os `PING`/`PONG` indo às
  duas instâncias e, em seguida, o `GET`/`META` indo **apenas** à escolhida.
- **ACKs e retransmissões:** rode `make downloadFile LOSS=0.05` e capture um
  `DATA`, seu `ACK`, e um `DATA` retransmitido.

---

## 10. Testes automatizados

```sh
make test     # suíte completa (go test ./...)
make vet      # análise estática do compilador
make lint     # staticcheck
make fuzz     # fuzz do decodificador de cabeçalho (30 s)
make race     # testes com detector de corrida (precisa de cgo)
make check    # test + vet
```

Cobertura por pacote: `wire` (codec + vetor dourado + fuzz), `transport` (janela
deslizante, RTO, perdas), `discovery` (seleção mini-CDN), `server` (e2e),
`files`, `auth`.

---

## 11. Checklist de evidências para o relatório

- [ ] Hash original e recebido iguais (download e upload) — §5
- [ ] 4 cenários com RTT/throughput/perda/retransmissões, arquivo ≥ 80 MB — §6 (`make perf`)
- [ ] Gráficos dos resultados — [experimentos](experimentos/README.md)
- [ ] Janela deslizante vs. stop-and-wait — §6 (`make window-compare`)
- [ ] Mini-CDN: `probe` mostrando a escolha + impacto no desempenho — §7
- [ ] Capturas do Wireshark: seleção de servidor e ACK/retransmissão — §9
- [ ] (bônus) Dashboard web — §8 · (bônus) deploy na nuvem — [deploy/gcp](../deploy/gcp/README.md)

Compile o relatório com `make report` (gera `article/main.pdf`).

---

## 12. Problemas comuns

| Sintoma | Causa provável / solução |
| --- | --- |
| `senha incorreta` | `PASSWORD` diferente entre cliente e servidor |
| `servidor nao responde` | servidor no ar? porta/firewall liberados? `SERVER` certo? |
| `address already in use` | servidor anterior ainda rodando — `make stop` e tente de novo |
| cliente não recebe PONG | porta UDP bloqueada, ou servidor em `127.0.0.1` em vez de `:9000` |
| `arquivo não encontrado` | nome não existe no `DIR` do servidor (confira com `make list`) |
| RTTs quase iguais no `probe` | use `make mini-cdn` (atraso local) ou a topologia local+nuvem (§7) |
| goodput baixo sem perda | janela pequena; aumente `WINDOW` |
