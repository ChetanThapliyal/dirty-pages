variable "project_id" {
  description = "Google Cloud project that pays for the server."
  type        = string

  validation {
    condition     = var.project_id != ""
    error_message = "Set project_id in terraform.tfvars."
  }
}

variable "ssh_public_key_file" {
  description = "Public key allowed to log in."
  type        = string
  default     = "~/.ssh/id_ed25519.pub"
}

variable "running" {
  description = "false stops the server and keeps its disk."
  type        = bool
  default     = true
}

variable "machine_type" {
  description = "Must be an Intel type with nested virtualization, such as N2."
  type        = string
  default     = "n2-standard-4"

  validation {
    condition     = startswith(var.machine_type, "n2-")
    error_message = "Use an n2- type. E2, N2D and Arm types cannot run virtual machines."
  }
}

variable "zone" {
  type    = string
  default = "us-central1-a"
}

variable "disk_gb" {
  description = "virtax's storage file takes 64 GiB of this by default."
  type        = number
  default     = 100
}

variable "max_hours" {
  description = "Google stops the server after this many hours. The timer restarts at each start."
  type        = number
  default     = 4

  validation {
    condition     = var.max_hours >= 1 && var.max_hours <= 24
    error_message = "Choose between 1 and 24 hours."
  }
}
