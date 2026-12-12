resource "yoto_audio" "sleepy_fox" {
  file = "${path.module}/stories/01 The Sleepy Fox.mp3"

  # Optional: very long files may need more than the default 30m.
  timeouts = {
    create = "60m"
  }
}
