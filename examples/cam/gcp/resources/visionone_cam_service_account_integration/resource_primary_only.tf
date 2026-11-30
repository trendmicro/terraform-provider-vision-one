# Example: GCP Core Feature onboarding with primary_only
#
# The service account and its project-level IAM live only in the primary project. Projects under
# the folder are onboarded to Vision One by the primary connector's automatic onboarding, using the
# read-only node scan roles granted once at the folder node. No per-project feature resources are
# created for the member projects.

terraform {
  required_providers {
    visionone = {
      source = "trendmicro/vision-one"
    }
  }
}

provider "visionone" {
  api_key       = "your-vision-one-api-key"
  regional_fqdn = "https://api.xdr.trendmicro.com"
}

resource "visionone_cam_iam_custom_role" "cam_role" {
  project_id  = "my-management-project"
  title       = "Vision One CAM Service Account Role"
  description = "Custom role for Vision One CAM service account in the primary project"
}

resource "visionone_cam_gcp_scan_role" "scan_role" {
  project_id      = "my-management-project" # used for GCP authentication
  organization_id = "123456789012"
  role_id         = "trend_ai_auto_detect"
  title           = "Trend Vision One Auto-Detect Scan Role"
  description     = "Read-only discovery and scanning role bound at the folder node"
}

resource "time_rotating" "key_rotation" {
  rotation_days = 90
}

resource "visionone_cam_service_account_integration" "primary_only" {
  depends_on = [visionone_cam_iam_custom_role.cam_role, visionone_cam_gcp_scan_role.scan_role, time_rotating.key_rotation]

  central_management_project_id_in_folder = "my-management-project"

  # Bind roles and primary_project_roles only on the primary project; the folder is not enumerated.
  primary_only = true

  account_id   = "visionone-cam-core-sa"
  display_name = "Vision One CAM Service Account - Core Feature"
  description  = "Service account for Core Feature onboarding of the folder"

  roles = [
    "roles/viewer",
  ]

  primary_project_roles = [
    visionone_cam_iam_custom_role.cam_role.name,
  ]

  # Still granted once at the folder node, so every project under the folder can be discovered and scanned.
  node_scan_roles = [
    visionone_cam_gcp_scan_role.scan_role.name,
    "roles/viewer",
  ]

  rotation_time = time_rotating.key_rotation.rotation_rfc3339
}

# bound_projects / bound_project_numbers contain only the primary project.
resource "visionone_cam_connector_gcp" "primary" {
  name                      = "CAM GCP Connector - Core Feature"
  project_number            = visionone_cam_service_account_integration.primary_only.bound_project_numbers[0]
  service_account_id        = visionone_cam_service_account_integration.primary_only.service_account_unique_id
  service_account_key       = visionone_cam_service_account_integration.primary_only.private_key
  is_cam_cloud_asrm_enabled = true

  # Not set by primary_only: enable automatic onboarding so projects under the folder are registered.
  is_auto_detect_enabled         = true
  auto_detection_organization_id = "123456789012"

  folder = {
    id           = "123456789"
    display_name = "My Folder"
  }
}
