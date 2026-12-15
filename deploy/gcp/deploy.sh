#!/usr/bin/env bash
# Uso: ./deploy.sh   (variaveis abaixo podem ser sobrescritas pelo ambiente)
#
# O arquivo de teste e gerado na VM em vez de enviado: subir 80 MiB por SSH e
# lento, e o gerador deterministico (AES-CTR com semente fixa) produz o mesmo
# conteudo localmente, entao os dois servidores da mini-CDN servem o mesmo
# SHA-256.
set -euo pipefail

cd "$(dirname "$0")"
REPO_ROOT="$(cd ../.. && pwd)"

SIGMA_PASSWORD="${SIGMA_PASSWORD:-segredo}"
UDP_PORT="${UDP_PORT:-9000}"
DASH_PORT="${DASH_PORT:-8080}"
WINDOW="${WINDOW:-1024}"
FILE_NAME="${FILE_NAME:-teste.bin}"
FILE_SIZE="${FILE_SIZE:-83886080}"  # 80 MiB
FILE_SEED="${FILE_SEED:-sigma-rc2}" # mesma semente = mesmo arquivo
GOARCH_TARGET="${GOARCH_TARGET:-amd64}"
SSH_KEY="${SSH_KEY:-$HOME/.ssh/id_ed25519}"

SSH_OPTS=(-i "$SSH_KEY" -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 -o UserKnownHostsFile="$HOME/.ssh/known_hosts")

# SIGMA_IP permite usar uma VM criada a mao, sem estado do tofu.
if [ -n "${SIGMA_IP:-}" ]; then
  IP="$SIGMA_IP"
  REMOTE_USER="${SIGMA_SSH_USER:-$USER}"
else
  TF=tofu
  command -v tofu >/dev/null 2>&1 || TF=terraform
  IP="$("$TF" output -raw server_ip)"
  REMOTE_USER="$("$TF" output -raw ssh_user)"
fi
REMOTE_DIR="/home/${REMOTE_USER}/sigma"
if [ -z "$IP" ]; then
  echo "erro: sem IP. Defina SIGMA_IP=<ip-externo> (VM manual) ou rode 'tofu apply'." >&2
  exit 1
fi
echo "VM na nuvem: ${REMOTE_USER}@${IP}"

# Binario estatico (CGO_ENABLED=0) para nao depender da libc da imagem.
echo "compilando sigma-server para linux/${GOARCH_TARGET}..."
BIN="$(mktemp -d)/sigma-server"
( cd "$REPO_ROOT" && nix develop path:. -c env GOOS=linux GOARCH="$GOARCH_TARGET" CGO_ENABLED=0 go build -o "$BIN" ./cmd/sigma-server )
echo "binario: $(du -h "$BIN" | cut -f1)"

gen_file_cmd="openssl enc -aes-256-ctr -pass pass:${FILE_SEED} -nosalt -in /dev/zero 2>/dev/null | head -c ${FILE_SIZE} > ${REMOTE_DIR}/shared/${FILE_NAME}"

echo "aguardando SSH em $IP..."
for _ in $(seq 1 60); do
  if ssh "${SSH_OPTS[@]}" "${REMOTE_USER}@${IP}" true 2>/dev/null; then break; fi
  sleep 5
done

ssh "${SSH_OPTS[@]}" "${REMOTE_USER}@${IP}" "mkdir -p ${REMOTE_DIR}/shared"
scp "${SSH_OPTS[@]}" "$BIN" "${REMOTE_USER}@${IP}:${REMOTE_DIR}/sigma-server"
ssh "${SSH_OPTS[@]}" "${REMOTE_USER}@${IP}" \
  "chmod +x ${REMOTE_DIR}/sigma-server; [ -f ${REMOTE_DIR}/shared/${FILE_NAME} ] || { echo 'gerando arquivo de teste...'; ${gen_file_cmd}; }; sha256sum ${REMOTE_DIR}/shared/${FILE_NAME}"

ssh "${SSH_OPTS[@]}" "${REMOTE_USER}@${IP}" "bash -s" <<REMOTE
set -e
umask 077
printf 'SIGMA_PASSWORD=%s\n' '${SIGMA_PASSWORD}' > ${REMOTE_DIR}/env
sudo tee /etc/systemd/system/sigma.service >/dev/null <<UNIT
[Unit]
Description=Sigma server
After=network-online.target
Wants=network-online.target

[Service]
User=${REMOTE_USER}
EnvironmentFile=${REMOTE_DIR}/env
ExecStart=${REMOTE_DIR}/sigma-server -bind :${UDP_PORT} -dir ${REMOTE_DIR}/shared -window ${WINDOW} -dashboard :${DASH_PORT}
Restart=on-failure

[Install]
WantedBy=multi-user.target
UNIT
sudo systemctl daemon-reload
sudo systemctl enable --now sigma.service
sleep 1
sudo systemctl --no-pager --lines=5 status sigma.service || true
REMOTE

echo
echo "servidor na nuvem no ar."
echo
echo "1) suba o SEGUNDO servidor na sua maquina (outro terminal), com o mesmo arquivo:"
echo "   mkdir -p shared"
echo "   openssl enc -aes-256-ctr -pass pass:${FILE_SEED} -nosalt -in /dev/zero 2>/dev/null | head -c ${FILE_SIZE} > shared/${FILE_NAME}"
echo "   export SIGMA_PASSWORD='${SIGMA_PASSWORD}'"
echo "   bin/sigma-server -bind :${UDP_PORT} -dir shared -window ${WINDOW} -dashboard :${DASH_PORT}"
echo
echo "2) rode o cliente (escolhe o de menor RTT, deve ser o local):"
echo "   export SIGMA_PASSWORD='${SIGMA_PASSWORD}'"
echo "   bin/sigma-client -servers ${IP}:${UDP_PORT},127.0.0.1:${UDP_PORT} -pings 10 probe"
echo "   bin/sigma-client -servers ${IP}:${UDP_PORT},127.0.0.1:${UDP_PORT} -o downloads get ${FILE_NAME}"
echo "   # para medir o impacto, force a nuvem:"
echo "   bin/sigma-client -server ${IP}:${UDP_PORT} -o downloads get ${FILE_NAME}"
echo
echo "dashboard da nuvem: http://${IP}:${DASH_PORT}"
echo "logs:               ssh ${REMOTE_USER}@${IP} 'journalctl -u sigma -f'"
