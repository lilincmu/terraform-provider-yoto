## 0.1.0 (December 12, 2026)

FEATURES:

* **New Resource:** `yoto_card` manages a *Make Your Own* playlist: title, description, cover, playback config
  (`autoadvance`, `resume_timeout`, `shuffle`), chapters and tracks (uploaded audio or streams). Cards are never
  replaced, settings made in the Yoto app are preserved, and destroy deletes the card only with `allow_delete = true`.
* **New Resource:** `yoto_audio` uploads an audio file and waits for Yoto to transcode it. Files Yoto already has
  are not uploaded again.
* **New Resource:** `yoto_cover_image` uploads a cover image.
* **New Resource:** `yoto_icon` uploads a 16x16 display icon.
* **New Data Source:** `yoto_cards` lists your cards.
* **New Data Source:** `yoto_public_icons` lists Yoto's public display icons, filtered by tag or title.
* `terraform import` for `yoto_card`.
* `login` subcommand: OAuth 2.0 login with PKCE, using a public client you register at yoto.dev. Tokens are kept in
  a credentials file, refreshed automatically and never written to Terraform state.
