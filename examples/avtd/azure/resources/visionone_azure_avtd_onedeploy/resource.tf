resource "visionone_azure_avtd_onedeploy" "example" {
  storage_account_name = "exampleaccount"
  storage_account_url  = "https://exampleaccount.blob.core.windows.net"
  storage_account_key  = var.storage_account_key
  container            = "functionapps"
  blob_name            = "onedeploy/FuncAppDispatch.zip/released-package.zip"
  function_app_id      = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/example-rg/providers/Microsoft.Web/sites/example-dispatch-fx"
  function_app_name    = "example-dispatch-fx"
  azure_environment    = "public"
  trigger              = visionone_azure_avtd_package.example.id
}
