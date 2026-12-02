variable "gcp_project_id" {
  description = "The GCP project ID"
  type        = string
}

variable "gcp_region" {
  description = "The GCP region to deploy resources"
  type        = string
  default     = "us-central1"
}

variable "service_name" {
  description = "The name of the Cloud Run service"
  type        = string
  default     = "back-prices"
}

variable "image_url" {
  description = "The Docker image URL (Artifact Registry)"
  type        = string
}

variable "invoker_service_account" {
  description = "Fully-qualified email granted roles/run.invoker (scheduler or gateway). Empty keeps the service private with no invoker besides the project admins"
  type        = string
  default     = ""
}

variable "database_url" {
  description = "The Postgres connection string of the production database"
  type        = string
  sensitive   = true
}

variable "sefaz_token" {
  description = "Gov.br JWT used by the watch list check (expires in about 1 h)"
  type        = string
  sensitive   = true
  default     = ""
}

variable "deepseek_api_key" {
  description = "DeepSeek API key used to filter the offers (empty disables the filter)"
  type        = string
  sensitive   = true
  default     = ""
}

variable "discord_webhook" {
  description = "Discord webhook of the price alerts channel (empty disables the alerts)"
  type        = string
  sensitive   = true
  default     = ""
}

variable "discord_alerts_webhook" {
  description = "Discord webhook of the operational alerts channel, used for the SEFAZ 401 (empty disables it)"
  type        = string
  sensitive   = true
  default     = ""
}

variable "sefaz_timeout_seconds" {
  description = "Timeout of one SEFAZ call"
  type        = number
  default     = 20
}

variable "deepseek_timeout_seconds" {
  description = "Timeout of one DeepSeek call"
  type        = number
  default     = 30
}

variable "check_timeout_seconds" {
  description = "Timeout of one full run of POST /v1/watch-items/check"
  type        = number
  default     = 240
}
