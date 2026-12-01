resource "visionone_azure_avtd_download" "example" {
  source_url = "https://example-bucket.s3.us-west-2.amazonaws.com/azure-stack/functions/main/FuncAppDispatch.zip"
  local_path = "${path.module}/downloaded_zips/FuncAppDispatch.zip"
  triggers   = timestamp()
}
