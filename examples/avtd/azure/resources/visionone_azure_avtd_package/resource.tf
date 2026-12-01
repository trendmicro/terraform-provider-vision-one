resource "visionone_azure_avtd_package" "example" {
  source_url           = "https://example-bucket.s3.us-west-2.amazonaws.com/azure-stack/functions/main/FuncAppDispatch.zip"
  local_path           = "${path.module}/downloaded_zips/FuncAppDispatch.zip"
  blob_name            = "FuncAppDispatch.zip"
  storage_account_url  = "https://exampleaccount.blob.core.windows.net"
  storage_account_name = "exampleaccount"
  storage_account_key  = var.storage_account_key
  container            = "functionapps"
  download_id          = visionone_azure_avtd_download.example.id
  content_hash         = visionone_azure_avtd_download.example.content_hash
}
