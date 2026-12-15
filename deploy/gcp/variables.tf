variable "project" {
  type        = string
  description = "ID do projeto no Google Cloud (nao o numero)."
}

variable "region" {
  type        = string
  default     = "us-central1"
  description = "Regiao. Para e2-micro gratuito use us-west1, us-central1 ou us-east1."
}

variable "zone" {
  type        = string
  default     = "us-central1-a"
  description = "Zona dentro da regiao."
}

variable "machine_type" {
  type        = string
  default     = "e2-micro"
  description = "Tipo da VM. e2-micro e Always Free nas regioes us-west1/us-central1/us-east1."
}

variable "image" {
  type        = string
  default     = "ubuntu-os-cloud/ubuntu-2204-lts"
  description = "Imagem do boot disk (familia)."
}

variable "ssh_user" {
  type        = string
  default     = "sigma"
  description = "Usuario Linux criado na VM para acesso SSH (par da chave publica)."
}

variable "ssh_public_key" {
  type        = string
  default     = "~/.ssh/id_ed25519.pub"
  description = "Chave SSH publica instalada na VM (o par privado e usado por deploy.sh)."
}

variable "udp_port" {
  type        = number
  default     = 9000
  description = "Porta UDP do servidor Sigma."
}

variable "dashboard_port" {
  type        = number
  default     = 8080
  description = "Porta TCP do dashboard web."
}

variable "client_cidr" {
  type        = string
  default     = "0.0.0.0/0"
  description = "De onde cliente/SSH/dashboard podem acessar. Restrinja ao seu IP (ex.: 203.0.113.4/32) para mais seguranca."
}
