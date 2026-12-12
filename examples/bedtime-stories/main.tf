# A bedtime-stories card built from a folder of mp3s.
#
#   stories/01 The Sleepy Fox.mp3
#   stories/02 The Moonlit Garden.mp3
#   cover.png
#
# Each file becomes one chapter, ordered by file name. Add a file and apply
# to append a chapter. Inserting one in the middle renumbers the chapters
# after it, which resets the player's resume position for them.

terraform {
  required_providers {
    yoto = {
      source  = "lilincmu/yoto"
      version = "~> 0.1"
    }
  }
}

provider "yoto" {}

locals {
  stories = sort(fileset("${path.module}/stories", "*.mp3"))
}

resource "yoto_audio" "story" {
  for_each = toset(local.stories)
  file     = "${path.module}/stories/${each.value}"
}

resource "yoto_cover_image" "cover" {
  file = "${path.module}/cover.png"
}

data "yoto_public_icons" "all" {}

resource "yoto_card" "bedtime" {
  title       = "Bedtime stories"
  description = "Stories for sleepy heads"
  cover_url   = yoto_cover_image.cover.media_url

  config = {
    autoadvance = "none" # stop after each story
  }

  chapters = [
    for f in local.stories : {
      # "01 The Sleepy Fox.mp3" -> "The Sleepy Fox"
      title  = trimspace(replace(trimsuffix(f, ".mp3"), "/^[0-9]+/", ""))
      icon   = data.yoto_public_icons.all.by_title["crescent moon"]
      tracks = [{ title = trimspace(replace(trimsuffix(f, ".mp3"), "/^[0-9]+/", "")), audio = yoto_audio.story[f] }]
    }
  ]

  # Destroying this resource only forgets the card unless this is true.
  # allow_delete = true
}

output "card_id" {
  value = yoto_card.bedtime.card_id
}

output "total_minutes" {
  value = floor(yoto_card.bedtime.total_duration / 60)
}
