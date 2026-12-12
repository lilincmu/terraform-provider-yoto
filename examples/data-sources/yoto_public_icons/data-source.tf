data "yoto_public_icons" "all" {}

data "yoto_public_icons" "space" {
  tag = "space"
}

locals {
  moon_icon = data.yoto_public_icons.all.by_title["crescent moon"]
}
