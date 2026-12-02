terraform {
  backend "gcs" {
    prefix = "terraform/state/back-prices"
  }
}
