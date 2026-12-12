# Design notes

How the provider relies on the Yoto API. These behaviours were observed against the live API during development
and are encoded in the in-memory fake (`internal/fakeyoto`) and the tests, so the tests need no Yoto account.

## Cards (`POST /content`)

- An update is a **shallow top-level merge**: a top-level key that is not sent keeps its stored value, but a key
  that is sent replaces the stored one entirely. Sending a `content` object without `editSettings`, for example,
  drops them. So the provider reads the card, changes only the fields it manages and posts the whole object back.
- Posting the GET body back is accepted; the provider drops `_id` first.
- Track `uid`s are not stored, so they can't identify a track across updates. Chapters are matched to the
  stored card by their track URLs (all of them, then the first), then by title, then by position. Chapters or
  tracks with identical audio are told apart by title. The first track and the title count only when no other
  chapter shares them. A track keeps its unmanaged fields when the matched chapter has a track with the same
  `trackUrl`. App-set keys of matched chapters and tracks are reserved for them, and track `uid`s are kept
  unique across the card.
- A deleted card can still be fetched and comes back with `"deleted": true`. The provider treats that as gone.
- The provider stores the card's `updatedAt` in private state and refuses an update when the card changed on Yoto
  since the last refresh.

## Media

- Audio uploads take a `sha256` hint. If Yoto already has a file with that hash, the response has no upload URL
  and the transcode result is available straight away, so re-uploading known audio takes about a second.
- Uploading the same bytes again gives the same transcoded hash.
- A transcode is polled until it is ready; the poll can return 404 for a while before the upload is registered.
  The provider keeps polling through 404s for up to 10 minutes (or until `timeouts.create`, if sooner) before
  reporting that the upload may have been rejected. A 30-minute file took well under a minute to transcode.
- Uploading an identical cover image or display icon again returns the same media URL or id.
- Uploaded media can't be deleted through the API.

## Auth

- Login is OAuth 2.0 authorization code with PKCE on a loopback callback, using a public client each user
  registers at yoto.dev. No client id ships with the provider.
- Refresh tokens rotate. Refreshes are serialised with a file lock next to the credentials file, so concurrent
  Terraform runs don't consume the same refresh token twice.
