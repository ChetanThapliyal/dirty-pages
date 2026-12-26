output "ssh" {
  value = "ssh ubuntu@${google_compute_address.this.address}"
}

output "status" {
  value = google_compute_instance.this.desired_status
}
