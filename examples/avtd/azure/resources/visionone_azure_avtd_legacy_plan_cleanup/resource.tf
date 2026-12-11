# In each module that used to declare an old shared plan: forget it, so Terraform does
# not delete it in parallel with its apps.
removed {
  from = azurerm_service_plan.common_service_plan
  lifecycle {
    destroy = false
  }
}

# Once per stack: delete every old plan once the apps on it are gone.
resource "visionone_azure_avtd_legacy_plan_cleanup" "example" {
  subscription_id   = "00000000-0000-0000-0000-000000000000"
  azure_environment = "public"
  plans = [
    {
      resource_group_name = "v1common12345678-rg-trend-micro-share"
      name                = "v1common12345678-eastus2-asp-common"
    },
    {
      resource_group_name = "v1avtd12345678-rg-trend-micro-sentry-us"
      name                = "v1avtd12345678-eastus2-asp-sentry"
    },
  ]
}
