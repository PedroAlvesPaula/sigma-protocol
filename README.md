# Sigma Protocol

Transferência confiável de arquivos sobre UDP (Redes de Computadores II, UFOP).
Cabeçalho binário próprio, janela deslizante com Selective Repeat, RTO
adaptativo, verificação SHA-256, autenticação por desafio/resposta, seleção de
servidor por RTT (mini-CDN), dashboard web e implantação em nuvem (GCP).

- Enunciado: [tp-rc2.pdf](tp-rc2.pdf)
- Relatório (modelo SBC): [article/main.pdf](article/main.pdf)
- Especificação do protocolo: [docs/protocolo.md](docs/protocolo.md)
- Aplicação, autenticação e mini-CDN: [docs/aplicacao.md](docs/aplicacao.md)
- Guia completo de testes e experimentos: [docs/testar.md](docs/testar.md)
- Dashboard web: [docs/dashboard.md](docs/dashboard.md)
- Implantação na nuvem: [deploy/gcp/README.md](deploy/gcp/README.md)

## Requisitos

- Linux (qualquer distribuição) com `make`, `bash` e `curl`/`head` comuns.
- **Go 1.25 ou mais novo** ([go.dev/dl](https://go.dev/dl/)). Confira com
  `go version`. Com uma versão mais antiga (1.21+) e acesso à internet, o
  próprio `go` baixa a versão certa automaticamente.
- Opcional: `latexmk` + TeX Live para compilar o relatório; `gcc` para
  `make race`; Wireshark para abrir as capturas.

Quem usa Nix pode pular a instalação: `nix develop` (ou `nix-shell`) abre um
shell com Go, LaTeX e as ferramentas. O Makefile usa o `go` do PATH e só
recorre ao Nix quando não encontra um.

## Compilar

```sh
make build          # gera bin/sigma-server e bin/sigma-client
# ou, sem make:
go build -o bin/ ./cmd/...
```

## Executar

A senha vem da variável de ambiente `SIGMA_PASSWORD` (não de flag, para não
aparecer no `ps`). O Makefile usa `segredo` por padrão.

Num terminal, gere um arquivo de teste de 80 MiB e suba o servidor com o
dashboard:

```sh
make init           # build + shared/teste.bin + servidor em 127.0.0.1:9000
                    # dashboard em http://localhost:8080
```

Em outro terminal, use o cliente:

```sh
make list           # lista os arquivos do servidor
make downloadFile   # baixa teste.bin para downloads/ e confere o SHA-256
make sendFile       # envia shared/teste.bin
```

`make help` lista todos os alvos. Qualquer parâmetro pode ser sobrescrito,
por exemplo `make downloadFile FILE=outro.bin WINDOW=64 LOSS=0.05`.

Os mesmos passos sem o Makefile:

```sh
mkdir -p shared downloads
head -c 83886080 /dev/urandom > shared/teste.bin
export SIGMA_PASSWORD=segredo

bin/sigma-server -bind 127.0.0.1:9000 -dir shared -dashboard :8080 &

bin/sigma-client -server 127.0.0.1:9000 list
bin/sigma-client -server 127.0.0.1:9000 -o downloads get teste.bin
bin/sigma-client -server 127.0.0.1:9000 put caminho/do/arquivo
```

As flags vêm antes do comando (`-h` lista todas). As principais:

| Flag | Onde | Para que serve |
| --- | --- | --- |
| `-bind` | servidor | endereço UDP (`:9000` aceita conexões de outras máquinas) |
| `-dir` | servidor | diretório servido e onde os uploads são gravados |
| `-server` / `-servers` | cliente | um servidor, ou uma lista para a mini-CDN escolher pelo RTT |
| `-o` | cliente | diretório de destino dos downloads |
| `-window` | ambos | janela em blocos (padrão 32; o Makefile usa 1024) |
| `-rto` | ambos | RTO inicial, antes da primeira medição de RTT |
| `-sim-loss`, `-sim-delay` | ambos | simulam perda e atraso na própria aplicação (sem `tc netem`) |
| `-dashboard` | ambos | endereço HTTP do dashboard (ex.: `:8080`) |
| `-csv` | cliente | acrescenta as métricas da transferência num CSV |

### Mini-CDN

```sh
make mini-cdn       # dois servidores locais, um com +40 ms; o cliente escolhe o mais rápido
make probe SERVERS=136.66.39.190:9000,127.0.0.1:9000   # nuvem x local
```

### Cenários de desempenho

```sh
make perf           # C1..C4 (RTT 25/100/100/400 ms, perda 0/0/5/5%), CSVs em results/
make window-compare # stop-and-wait (W=1) x janela deslizante (W=1024)
```

### Nuvem

O servidor está implantado no Google Cloud em `136.66.39.190` (UDP 9000,
dashboard em http://136.66.39.190:8080). Para comparar com o local:

```sh
make cloud-probe    # RTT da nuvem x servidor local
make cloud-download # baixa teste.bin direto da nuvem
```

Como provisionar e reimplantar: [deploy/gcp/README.md](deploy/gcp/README.md).

## Testes

```sh
make test           # testes de unidade e ponta a ponta (com perda, duplicação, corrupção)
make vet
make race           # precisa de gcc
make fuzz           # fuzz do decodificador do cabeçalho
```

## Relatório

```sh
make report         # gera article/main.pdf (precisa de latexmk)
```
