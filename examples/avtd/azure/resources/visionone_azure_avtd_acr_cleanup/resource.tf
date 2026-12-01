resource "visionone_azure_avtd_acr_cleanup" "example" {
  subscription_id   = "00000000-0000-0000-0000-000000000000"
  resource_prefix   = "v1avtd"
  location          = "westus"
  azure_environment = "public"
}
