provider "google" {
  project = var.gcp_project_id
  region  = var.gcp_region
}

locals {
  # Deterministic Cloud Run URL, the one the Cloud Run docs recommend for
  # service-to-service calls: it can be built before the service exists, so the
  # service receives its own URL (task target and OIDC audience) without a
  # Terraform cycle. The check route ignores the token: it only exists so Cloud
  # Run accepts the call.
  service_url = "https://${var.service_name}-${data.google_project.current.number}.${var.gcp_region}.run.app"
}

data "google_project" "current" {}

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
    # A watch list run is bounded by alerts.CheckTimeout (240s in the code), so
    # the request timeout keeps a 60s margin over it.
    timeout = "300s"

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
        name  = "DEEPSEEK_API_KEY"
        value = var.deepseek_api_key
      }
      env {
        name  = "DISCORD_WEBHOOK"
        value = var.discord_webhook
      }
      env {
        name  = "DISCORD_WEBHOOK_ALERTS"
        value = var.discord_alerts_webhook
      }
      # Cron path: the route enqueues a Cloud Tasks task (queue and task names
      # are code constants) and answers 202; the task calls the check route back.
      env {
        name  = "GCP_PROJECT_ID"
        value = var.gcp_project_id
      }
      env {
        name  = "GCP_LOCATION"
        value = var.gcp_region
      }
      env {
        name  = "SERVICE_URL"
        value = local.service_url
      }
      # Telemetry (Grafana Cloud via OTLP). Empty endpoint disables it and the
      # service keeps logging to stdout only. SERVICE_VERSION is the image tag,
      # so traces and metrics carry the revision that produced them.
      env {
        name  = "OTEL_EXPORTER_OTLP_ENDPOINT"
        value = var.otel_exporter_endpoint
      }
      env {
        name  = "OTEL_EXPORTER_OTLP_HEADERS"
        value = var.otel_exporter_headers
      }
      env {
        name  = "SERVICE_VERSION"
        value = var.image_url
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
