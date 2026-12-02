provider "google" {
  project = var.gcp_project_id
  region  = var.gcp_region
}

resource "google_service_account" "app_sa" {
  account_id   = "back-prices-app-sa"
  display_name = "Service Account for back-prices"
}

resource "google_cloud_run_v2_service" "api" {
  name     = var.service_name
  location = var.gcp_region
  ingress  = "INGRESS_TRAFFIC_ALL"

  deletion_protection = false

  template {
    # A run of POST /v1/watch-items/check is bounded by CHECK_TIMEOUT_SECONDS
    # (240 by default), so the request timeout follows it with a margin.
    timeout = "${var.check_timeout_seconds + 60}s"

    scaling {
      max_instance_count = 3
    }

    service_account = google_service_account.app_sa.email

    containers {
      image = var.image_url

      resources {
        cpu_idle = true

        limits = {
          cpu    = "1"
          memory = "512Mi"
        }
      }

      env {
        name  = "ENV"
        value = "PRODUCTION"
      }
      env {
        name  = "SERVICE_NAME"
        value = var.service_name
      }
      env {
        name  = "DATABASE_URL"
        value = var.database_url
      }
      env {
        name  = "SEFAZ_TOKEN"
        value = var.sefaz_token
      }
      env {
        name  = "SEFAZ_TIMEOUT_SECONDS"
        value = tostring(var.sefaz_timeout_seconds)
      }
      env {
        name  = "DEEPSEEK_API_KEY"
        value = var.deepseek_api_key
      }
      env {
        name  = "DEEPSEEK_TIMEOUT_SECONDS"
        value = tostring(var.deepseek_timeout_seconds)
      }
      env {
        name  = "DISCORD_WEBHOOK"
        value = var.discord_webhook
      }
      env {
        name  = "DISCORD_WEBHOOK_ALERTS"
        value = var.discord_alerts_webhook
      }
      env {
        name  = "CHECK_TIMEOUT_SECONDS"
        value = tostring(var.check_timeout_seconds)
      }
    }
  }
}

# Private by default: only the service account passed in
# invoker_service_account (scheduler or Kong) can call the service.
resource "google_cloud_run_v2_service_iam_member" "invoker" {
  count = var.invoker_service_account == "" ? 0 : 1

  name     = google_cloud_run_v2_service.api.name
  location = google_cloud_run_v2_service.api.location
  role     = "roles/run.invoker"
  member   = "serviceAccount:${var.invoker_service_account}"
}
