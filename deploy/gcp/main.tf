# Uma VM so: o segundo servidor da mini-CDN e a maquina local, e a diferenca
# de RTT entre os dois (ms vs dezenas de ms) ja basta para testar a escolha.
# e2-micro e disco pd-standard de 30 GB cabem no Always Free.
#
# Credenciais: gcloud auth application-default login

terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = ">= 5.0.0"
    }
  }
}

provider "google" {
  project = var.project
  region  = var.region
  zone    = var.zone
}

resource "google_compute_network" "vpc" {
  name                    = "sigma-net"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "subnet" {
  name          = "sigma-subnet"
  ip_cidr_range = "10.10.0.0/24"
  region        = var.region
  network       = google_compute_network.vpc.id
}

resource "google_compute_firewall" "allow" {
  name    = "sigma-allow"
  network = google_compute_network.vpc.id

  allow {
    protocol = "tcp"
    ports    = ["22", tostring(var.dashboard_port)]
  }
  allow {
    protocol = "udp"
    ports    = [tostring(var.udp_port)]
  }

  source_ranges = [var.client_cidr]
}

resource "google_compute_instance" "server" {
  name         = "sigma-server"
  machine_type = var.machine_type
  zone         = var.zone

  boot_disk {
    initialize_params {
      image = var.image
      size  = 30
      type  = "pd-standard"
    }
  }

  network_interface {
    subnetwork = google_compute_subnetwork.subnet.id
    access_config {} # IP publico efemero
  }

  metadata = {
    ssh-keys = "${var.ssh_user}:${trimspace(file(pathexpand(var.ssh_public_key)))}"
  }
}
