# Deploy no Google Cloud (Always Free) — mini-CDN com 1 VM

Provisiona **uma VM gratuita** (`e2-micro`) no GCP e sobe o `sigma-server` nela.
A **segunda** instância do servidor roda na **sua própria máquina** — então só
precisa de **1 VM na nuvem**. O cliente mede o RTT para os dois e escolhe o mais
próximo (o local), demonstrando a mini-CDN (seção 6) com uma diferença de RTT
natural.

```
          ┌─ servidor LOCAL (seu PC)      RTT ~1 ms   ◀── escolhido
cliente ──┤
          └─ servidor NUVEM (e2-micro)    RTT ~dezenas de ms
```

Login e `tofu apply` exigem uma conta GCP; rede, firewall, compilação, envio
do binário e serviço systemd são automatizados aqui.

## Custo

Cabe no **Always Free**: 1× `e2-micro` em `us-west1`/`us-central1`/`us-east1`,
com 30 GB de disco padrão. É preciso ter **faturamento (billing) ativo** no
projeto, mas o e2-micro no free tier não gera cobrança. `tofu destroy` remove
tudo ao final.

## Pré-requisitos (uma vez)

1. **Conta/projeto GCP** com billing ativo e a **Compute Engine API** habilitada:
   ```sh
   nix shell nixpkgs#google-cloud-sdk        # abre shell com o gcloud
   gcloud auth login
   gcloud config set project SEU_PROJECT_ID
   gcloud services enable compute.googleapis.com
   gcloud auth application-default login      # credenciais p/ o Terraform
   ```
2. **Ferramentas de IaC** (via nix):
   ```sh
   nix shell nixpkgs#opentofu                 # ou use 'terraform'
   ```
3. **Chave SSH**: já existe em `~/.ssh/id_ed25519` nesta máquina.

## Passo a passo

```sh
cd deploy/gcp

cp terraform.tfvars.example terraform.tfvars
$EDITOR terraform.tfvars        # preencha 'project' (e região/zona se quiser)

tofu init
tofu apply                      # confirme com "yes"; imprime o IP no fim

./deploy.sh                     # cross-compila, envia e sobe o servidor na nuvem
```

O `deploy.sh` imprime, no fim, os comandos prontos para subir o servidor local e
rodar o cliente.

## Testar (do seu PC)

```sh
# compile os binários locais (na raiz do repo)
nix develop path:. -c go build -o bin/ ./cmd/...

# 1) servidor LOCAL, servindo o MESMO arquivo (gerado de forma determinística)
mkdir -p shared
openssl enc -aes-256-ctr -pass pass:sigma-rc2 -nosalt -in /dev/zero 2>/dev/null | head -c 83886080 > shared/teste.bin
export SIGMA_PASSWORD='segredo'
bin/sigma-server -bind :9000 -dir shared -window 1024 -dashboard :8080 &

# 2) cliente: mede o RTT dos dois e escolhe (deve escolher o local)
IP=IP_DA_NUVEM     # o que o deploy.sh imprimiu
bin/sigma-client -servers $IP:9000,127.0.0.1:9000 -pings 10 probe
bin/sigma-client -servers $IP:9000,127.0.0.1:9000 -o downloads -csv docs/experimentos/cdn-auto.csv get teste.bin

# para medir o impacto, force a nuvem (o "longe"):
bin/sigma-client -server $IP:9000 -o downloads -csv docs/experimentos/cdn-lento.csv get teste.bin
```

Dashboards ao vivo: `http://127.0.0.1:8080` (local) e `http://IP_DA_NUVEM:8080`.

> O arquivo gerado com `openssl ... pass:sigma-rc2` é **byte a byte idêntico** ao
> gerado na VM (mesma semente), então os dois servidores têm o mesmo SHA-256 — a
> comparação é justa.

## Opções do deploy

Variáveis de ambiente do `deploy.sh`: `SIGMA_PASSWORD` (padrão `segredo`),
`FILE_SIZE` (padrão 80 MiB), `WINDOW` (1024), `UDP_PORT` (9000), `DASH_PORT`
(8080), `GOARCH_TARGET` (amd64).

## Operação e encerramento

```sh
ssh sigma@IP 'journalctl -u sigma -f'     # logs
ssh sigma@IP 'sudo systemctl restart sigma'
cd deploy/gcp && tofu destroy             # remove a VM e a rede
```

## Problemas comuns

- **`tofu apply` erro de billing/API:** ative o billing no projeto e
  `gcloud services enable compute.googleapis.com`.
- **Cliente não recebe PONG da nuvem:** firewall/região. Confira a regra
  `sigma-allow` (porta UDP) e se `client_cidr` não está restrito demais.
- **SSH recusado:** a chave em `ssh_public_key` deve ser o par de `~/.ssh/id_ed25519`;
  o usuário é o `ssh_user` (padrão `sigma`).
- **Cobrança inesperada:** confirme `machine_type = e2-micro`, `pd-standard` e uma
  das regiões gratuitas (us-west1/us-central1/us-east1).
