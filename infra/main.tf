locals {
  region = join("-", slice(split("-", var.zone), 0, 2))
  my_ip  = chomp(data.http.my_ip.response_body)
}

# The address you run Terraform from. Only it may reach SSH.
data "http" "my_ip" {
  url = "https://checkip.amazonaws.com"
}

# A network of our own: Google's default one opens SSH to everyone.
# virtax gives its machines 10.64.0.0/10, so this range stays clear of it.
resource "google_compute_network" "this" {
  name                    = "dirty-pages"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "this" {
  name          = "dirty-pages"
  network       = google_compute_network.this.id
  region        = local.region
  ip_cidr_range = "10.10.0.0/24"
}

resource "google_compute_firewall" "ssh" {
  name          = "dirty-pages-ssh"
  network       = google_compute_network.this.id
  source_ranges = ["${local.my_ip}/32"]

  allow {
    protocol = "tcp"
    ports    = ["22"]
  }
}

resource "google_compute_address" "this" {
  name   = "dirty-pages"
  region = local.region
}

resource "google_compute_instance" "this" {
  name                      = "dirty-pages"
  machine_type              = var.machine_type
  zone                      = var.zone
  desired_status            = var.running ? "RUNNING" : "TERMINATED"
  allow_stopping_for_update = true

  boot_disk {
    initialize_params {
      image = "ubuntu-os-cloud/ubuntu-2604-lts-amd64"
      size  = var.disk_gb
      type  = "pd-balanced"
    }
  }

  network_interface {
    subnetwork = google_compute_subnetwork.this.id
    network_ip = "10.10.0.10" # Fixed, because virtax's cluster file names it.

    access_config {
      nat_ip = google_compute_address.this.address
    }
  }

  advanced_machine_features {
    enable_nested_virtualization = true
    threads_per_core             = 2
  }

  scheduling {
    provisioning_model          = "STANDARD"
    automatic_restart           = false
    instance_termination_action = "STOP"

    max_run_duration {
      seconds = var.max_hours * 3600
    }
  }

  metadata = {
    enable-oslogin         = "FALSE"
    block-project-ssh-keys = "TRUE"
    ssh-keys               = "ubuntu:${trimspace(file(pathexpand(var.ssh_public_key_file)))}"

    # Google's image sets this to 1, and then virtax machines reach nothing outside.
    # Kept in metadata because metadata_startup_script replaces the server when it changes.
    startup-script = <<-EOT
      #!/bin/sh
      echo 'net.ipv4.conf.all.rp_filter = 2' > /etc/sysctl.d/61-rp-filter.conf
      sysctl -p /etc/sysctl.d/61-rp-filter.conf
    EOT
  }

  lifecycle {
    # A newer Ubuntu image must not replace a server that is set up.
    ignore_changes = [boot_disk[0].initialize_params[0].image]
  }
}
