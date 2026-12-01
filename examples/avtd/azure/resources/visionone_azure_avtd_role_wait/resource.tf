resource "visionone_azure_avtd_role_wait" "example" {
  scope             = "/subscriptions/00000000-0000-0000-0000-000000000000"
  azure_environment = "public"
  roles = [
    visionone_azure_avtd_role_definition.example.name
  ]
}
