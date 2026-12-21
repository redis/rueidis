# Installs the rueidisotelgcp dashboard from rueidis-client.json, the same file the Console and
# gcloud use:
#
#   terraform init
#   terraform apply -var project_id=PROJECT_ID

terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = ">= 5.0"
    }
  }
}

variable "project_id" {
  description = "The project that gets the dashboard."
  type        = string
}

provider "google" {
  project = var.project_id
}

# file() reads the JSON as it is, so the dashboard's ${...} variables stay untouched.
resource "google_monitoring_dashboard" "rueidis" {
  dashboard_json = file("${path.module}/rueidis-client.json")
}

output "dashboard_id" {
  value = google_monitoring_dashboard.rueidis.id
}

output "dashboards_page" {
  value = "https://console.cloud.google.com/monitoring/dashboards?project=${var.project_id}"
}
