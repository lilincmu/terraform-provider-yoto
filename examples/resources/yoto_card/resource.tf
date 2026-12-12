resource "yoto_card" "bedtime" {
  title       = "Bedtime stories"
  description = "Stories for sleepy heads"
  cover_url   = yoto_cover_image.bedtime.media_url

  config = {
    autoadvance = "next"
  }

  chapters = [
    {
      title  = "The Sleepy Fox"
      icon   = yoto_icon.sleepy_fox.icon
      tracks = [{ title = "The Sleepy Fox", audio = yoto_audio.sleepy_fox }]
    },
    {
      title = "Lullaby radio"
      tracks = [{
        title      = "Lullaby radio"
        stream_url = "https://radio.example.com/lullaby.mp3"
        format     = "mp3"
      }]
    },
  ]
}
