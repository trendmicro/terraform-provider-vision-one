resource "visionone_azure_avtd_role_definition" "example" {
  subscription_id   = "00000000-0000-0000-0000-000000000000"
  name              = "v1avtd-tm-sentry-rl"
  azure_environment = "public"

  definition = jsonencode({
    Name        = "v1avtd-tm-sentry-rl"
    IsCustom    = true
    Description = "Custom role for Trend Vision One Agentless Vulnerability and Threat Detection"
    Actions = [
      "Microsoft.Compute/disks/read",
      "Microsoft.Compute/snapshots/read"
    ]
    NotActions       = []
    AssignableScopes = ["/subscriptions/00000000-0000-0000-0000-000000000000"]
  })
}
