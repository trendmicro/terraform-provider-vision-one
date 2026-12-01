resource "visionone_azure_avtd_token_rotator" "example" {
  callback_url = var.logic_app_callback_url
  key_vault_id = "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/example-rg/providers/Microsoft.KeyVault/vaults/example-kv"
}
