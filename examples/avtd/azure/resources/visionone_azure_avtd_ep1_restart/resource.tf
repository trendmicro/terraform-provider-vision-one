resource "visionone_azure_avtd_ep1_restart" "example" {
  function_app_id   = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/example-rg/providers/Microsoft.Web/sites/example-dispatch-fx"
  function_app_name = "example-dispatch-fx"
  resource_group    = "example-rg"
  azure_environment = "public"
  trigger           = visionone_azure_avtd_package.example.id
}
