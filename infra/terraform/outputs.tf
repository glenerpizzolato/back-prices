output "service_url" {
  value       = google_cloud_run_v2_service.api.uri
  description = "The URL of the Cloud Run service"
}

output "service_account_email" {
  value       = google_service_account.app_sa.email
  description = "The email of the service account used by the app"
}

output "tasks_queue" {
  value       = google_cloud_tasks_queue.watch_items_check.name
  description = "The Cloud Tasks queue the cron route enqueues the check in"
}
