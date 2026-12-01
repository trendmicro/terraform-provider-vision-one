resource "visionone_azure_avtd_sync_functions" "example" {
  subscription_id        = "00000000-0000-0000-0000-000000000000"
  resource_prefix_common = "v1common"
  resource_prefix_sentry = "v1avtd"
  resource_prefix_vnet   = "v1vnet"
  sentry_enabled         = true
  vnet_enabled           = false
  sentry_regions         = 1
  vnet_regions           = 0
  arm_endpoint           = "https://management.azure.com"
  app_hostname_suffix    = "azurewebsites.net"
  azure_environment      = "public"
  run_id                 = timestamp()
}
