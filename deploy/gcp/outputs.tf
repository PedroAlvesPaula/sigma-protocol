output "server_ip" {
  description = "IP publico da VM."
  value       = google_compute_instance.server.network_interface[0].access_config[0].nat_ip
}

output "ssh_user" {
  description = "Usuario SSH da VM."
  value       = var.ssh_user
}

output "ssh" {
  description = "Comando SSH."
  value       = "ssh ${var.ssh_user}@${google_compute_instance.server.network_interface[0].access_config[0].nat_ip}"
}

output "next_step" {
  value = "Rode: ./deploy.sh  (envia o binario e sobe o servidor na nuvem). Depois suba um servidor local e rode: sigma-client -servers ${google_compute_instance.server.network_interface[0].access_config[0].nat_ip}:${var.udp_port},127.0.0.1:${var.udp_port} probe"
}
