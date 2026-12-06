# Cron path of the watch list: POST /v1/watch-items/check/cron answers 202 and
# enqueues a Cloud Tasks task; the task calls POST /v1/watch-items/check back,
# which runs inside a request. That keeps cpu_idle = true (no CPU allocated
# outside a request, no idle instance cost) and the 240s run still gets CPU.

locals {
  # The queue name is also a code constant (tasks.Queue in
  # internal/tasks/tasks.go). Change both together.
  watch_items_queue = "b-prices-default-queue"
}

resource "google_cloud_tasks_queue" "watch_items_check" {
  name     = local.watch_items_queue
  location = var.gcp_region

  # One check at a time: a second dispatch would spend SEFAZ token and LLM in
  # parallel with the first for no benefit.
  rate_limits {
    max_concurrent_dispatches = 1
    max_dispatches_per_second = 1
  }

  # The check answers 502 when every item failed (expired SEFAZ token, SEFAZ
  # down). A few retries cover a blip; max_attempts stops the loop instead of
  # retrying forever.
  retry_config {
    max_attempts  = 5
    min_backoff   = "60s"
    max_backoff   = "600s"
    max_doublings = 4
  }

  stackdriver_logging_config {
    sampling_ratio = 1
  }
}

# Identity of the task's OIDC token. It only needs roles/run.invoker on the
# service.
resource "google_service_account" "tasks_sa" {
  account_id   = "back-prices-tasks-sa"
  display_name = "Service Account for the Cloud Tasks of back-prices"
}

resource "google_cloud_run_v2_service_iam_member" "tasks_invoker" {
  name     = google_cloud_run_v2_service.api.name
  location = google_cloud_run_v2_service.api.location
  role     = "roles/run.invoker"
  member   = "serviceAccount:${google_service_account.tasks_sa.email}"
}

# Cloud Tasks signs the OIDC token with tasks_sa, so the app SA needs to act as
# it when creating the task.
resource "google_service_account_iam_member" "app_acts_as_tasks_sa" {
  service_account_id = google_service_account.tasks_sa.name
  role               = "roles/iam.serviceAccountUser"
  member             = "serviceAccount:${google_service_account.app_sa.email}"
}

resource "google_cloud_tasks_queue_iam_member" "app_enqueuer" {
  name     = google_cloud_tasks_queue.watch_items_check.name
  location = google_cloud_tasks_queue.watch_items_check.location
  role     = "roles/cloudtasks.enqueuer"
  member   = "serviceAccount:${google_service_account.app_sa.email}"
}
