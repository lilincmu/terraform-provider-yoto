terraform {
  required_providers {
    yoto = {
      source  = "lilincmu/yoto"
      version = "~> 0.1"
    }
  }
}

# Run `terraform-provider-yoto login --client-id <id>` once first.
provider "yoto" {
  # client_id        = "..."                                # default: YOTO_CLIENT_ID, then the credentials file
  # credentials_file = "~/.config/yoto/credentials.json"    # default
}
