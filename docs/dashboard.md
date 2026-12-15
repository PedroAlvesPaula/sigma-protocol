# Dashboard web

Interface web que mostra **ao vivo** as métricas de uma transferência Sigma
(seção 8 do enunciado, bônus): **RTT**, **throughput**, **perdas**,
**retransmissões** e **janela atual**. Não tem dependências externas (HTML/CSS/JS
puro, embutido no binário com `go:embed`), então funciona offline.

## Como funciona

O transporte (`internal/transport`) chama, periodicamente, um *hook* de
progresso (`Config.OnProgress`) com uma amostra do estado da transferência
(`transport.Snapshot`). O pacote `internal/dashboard` guarda a última amostra de
cada transferência e as serve por HTTP:

- `GET /` — página que se atualiza sozinha a cada 500 ms;
- `GET /api/stats` — JSON com a transferência atual e o histórico recente.

Quem envia os dados é sempre o **emissor** (RTT, retransmissões e janela são
métricas do lado que envia). No **download** o emissor é o **servidor**; no
**upload** é o **cliente**. Por isso o dashboard do servidor é o que mostra as
cinco métricas no cenário mais comum (download).

## Rodando no servidor (recomendado para download)

```sh
SIGMA_PASSWORD='segredo' ./bin/sigma-server -bind :9000 -dir ./shared -dashboard :8080
```

Abra `http://localhost:8080` (ou `http://IP_DO_SERVIDOR:8080` de outra máquina) e
dispare um `get` a partir do cliente. A página mostra a transferência em
andamento e um histórico das concluídas.

## Rodando no cliente (útil no upload)

```sh
./bin/sigma-client -servers IP:9000 -dashboard :8081 put arquivo80mb.bin
```

- No **upload (`put`)** o cliente é o emissor: aparecem as cinco métricas.
- No **download (`get`)** o cliente é o receptor: aparecem throughput, janela
  anunciada, duplicados/corrompidos e progresso (RTT e retransmissões são do
  emissor — veja-os no dashboard do servidor).

Ao terminar, o cliente mantém o dashboard no ar até `Ctrl-C`, para a última
amostra continuar visível.

## O que cada métrica significa

| Métrica | Emissor (servidor no download / cliente no upload) | Receptor (cliente no download) |
| ------ | --- | --- |
| **Throughput** | bytes confirmados · 8 / tempo | bytes escritos · 8 / tempo |
| **RTT** | médio/mín/máx (regra de Karn) | — (medido só pelo emissor) |
| **Janela atual** | janela efetiva + blocos em trânsito + janela do par | janela anunciada ao emissor |
| **Retransmissões** | DATA reenviados e % sobre o total | — |
| **Perdas** (receptor: "Descartes") | perda estimada = taxa de retransmissão | duplicados + corrompidos + fora da janela |

> A "perda estimada" do emissor é a taxa de retransmissão (proxy observável da
> perda). A taxa de perda "real" do experimento vem do simulador/`netem`, como
> descrito no artigo; o dashboard mostra o que o protocolo observa em tempo real.

## Opções

- `-dashboard ""` (padrão) desliga o dashboard.
- Pode usar qualquer porta livre (ex.: `-dashboard 127.0.0.1:8080` para só local,
  ou `-dashboard :0` para porta automática — o endereço efetivo é impresso no log).
