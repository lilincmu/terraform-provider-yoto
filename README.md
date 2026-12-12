# terraform-provider-yoto

> **Unofficial, community-maintained. Not affiliated with, endorsed by or supported by Yoto Limited.**
> This is an independent, third-party tool that uses the Yoto API. Works with Yoto.

A Terraform provider for Yoto *Make Your Own* (MYO) playlist cards.

- `yoto_audio`, `yoto_cover_image` and `yoto_icon` upload media. Yoto transcodes the audio.
- `yoto_card` manages a playlist: title, description, cover, playback config, chapters and tracks.
- The `yoto_cards` and `yoto_public_icons` data sources list your cards and Yoto's public icons.

See [docs/](docs/) for the reference, and [examples/bedtime-stories](examples/bedtime-stories/main.tf) for a full
example.

## Install

```hcl
terraform {
  required_providers {
    yoto = {
      source  = "lilincmu/yoto"
      version = "~> 0.1"
    }
  }
}

provider "yoto" {}
```

Then run `terraform init`.

## Authentication (once)

The provider has no built-in app credentials. You register your own app with Yoto and log in with it once.

1. Sign in at [yoto.dev](https://yoto.dev), open the Dashboard and register an app as a **Public Client**.
2. Set its callback URL to `http://127.0.0.1:8787/callback`.
3. Allow the scopes `user:content:view user:content:manage user:icons:manage offline_access`.
4. Run the provider binary's `login` subcommand with your app's client id. The binary's name and location depend on
   how you got it; see [Getting the binary](#getting-the-binary-to-run-login) below.

   ```sh
   <provider binary> login --client-id <your client id>
   ```

   A browser window opens. Log in, and the tokens are written to `~/.config/yoto/credentials.json`, readable only
   by you (mode 0600 on Unix). The client id is saved with them, so the provider and later logins reuse it and you
   don't need to pass it again. Add `--no-browser` to print the login URL instead.

Never commit or share the credentials file. Tokens are never written to Terraform state.

### Getting the binary to run `login`

`login` is a subcommand of the provider binary itself. Any of these works. On Windows the binary name ends in
`.exe`.

- **After `terraform init`**, run the copy Terraform downloaded:

  ```sh
  .terraform/providers/registry.terraform.io/lilincmu/yoto/<version>/<os>_<arch>/terraform-provider-yoto_v<version> login --client-id <id>
  ```

  If you use a plugin cache (`TF_PLUGIN_CACHE_DIR`), the binary is under the same path inside the cache. It is
  not on your `PATH`, so run it by this path.

- **With Go installed**: `go install github.com/lilincmu/terraform-provider-yoto@latest`, then run
  `terraform-provider-yoto login ...`. It is installed as `terraform-provider-yoto` in `$(go env GOPATH)/bin`.

- **From a release**: download the zip for your platform from the
  [GitHub releases](https://github.com/lilincmu/terraform-provider-yoto/releases), unzip it and run the
  `terraform-provider-yoto_v<version>` binary inside. On macOS, a file downloaded with a browser may be quarantined;
  clear that with `xattr -d com.apple.quarantine terraform-provider-yoto_v<version>`.

The `login` binary does not have to be the same version as the provider Terraform uses.

## Usage

The full example lives in this repository, so clone it first, or copy
[examples/bedtime-stories/main.tf](examples/bedtime-stories/main.tf) into a directory of your own.

```sh
git clone https://github.com/lilincmu/terraform-provider-yoto.git
cd terraform-provider-yoto/examples/bedtime-stories
cp /path/to/your/stories/*.mp3 stories/   # named so they sort in play order
cp /path/to/your/cover.png .
terraform init
terraform apply
```

Then link a physical MYO card to the new playlist in the Yoto app. The API can't do that step.

To manage a playlist that already exists, find its id with `data "yoto_cards"` and run
`terraform import yoto_card.bedtime <card_id>`.

You are responsible for having the rights to any audio and images you upload.

### Things to know

- **A card is never replaced.** Every change is an in-place update, so the physical card stays linked. Updates
  read the card, change only the fields Terraform manages and post it back, so settings made in the app survive.
- **`terraform destroy` doesn't delete cards** unless `allow_delete = true` is set. Without it, destroy only
  removes the card from state and prints a warning.
- **Uploaded media can't be deleted** through the API. Destroying `yoto_audio`, `yoto_cover_image` or `yoto_icon`
  only removes it from state. Re-uploading a file Yoto already has is skipped and takes about a second.
- **Chapters are matched by what they play**, then by title, then by position. Per-chapter settings made in the
  app (ambient colour, `availableFrom`, app-assigned keys and labels) stay with their chapter when you reorder,
  insert or remove chapters. Positional keys (`01`, `02`, ...) are renumbered, so inserting or moving a chapter
  resets the player's resume position for the ones after it. Appending is harmless.
- If the card was edited or deleted in the app after Terraform last read it, the update is refused instead of
  overwriting the change. Run `terraform apply` again.
- A 30-minute story takes about a minute to upload and transcode. `yoto_audio` waits up to `timeouts.create`
  (default 30m).
- If login stops working (for example, it says to log in again), run `login` again with the same binary as
  before. It reuses the saved client id.

## Configuration

| Provider argument  | Environment variable    | Default                            |
|--------------------|-------------------------|------------------------------------|
| `client_id`        | `YOTO_CLIENT_ID`        | the client id saved by `login`     |
| `credentials_file` | `YOTO_CREDENTIALS_FILE` | `~/.config/yoto/credentials.json`  |

`login` accepts the same two settings as `--client-id` and `--credentials-file`.

## Development

Needs Go (the version in [go.mod](go.mod)) and Terraform.

```sh
make build     # or: go build -o terraform-provider-yoto .
make test      # unit tests + end-to-end tests that drive the real terraform binary against an in-memory fake API
make vet
make lint      # golangci-lint, as in CI
make generate  # regenerate docs/ from the schema, templates/ and examples/
```

See [CONTRIBUTING.md](.github/CONTRIBUTING.md) before opening a pull request, and [SECURITY.md](SECURITY.md) for
reporting vulnerabilities.

CI (`.github/workflows/test.yml`) runs the same build, lint, generate check and tests on every pull request.
The tests need no Yoto account. `internal/fakeyoto` mimics the API behaviour the provider relies on; see
[DESIGN.md](DESIGN.md).

To try a local build with Terraform, point Terraform at it in `~/.terraformrc`, using the absolute path of your
checkout:

```hcl
provider_installation {
  dev_overrides {
    "lilincmu/yoto" = "/path/to/terraform-provider-yoto"
  }
  direct {}
}
```

With `dev_overrides`, skip `terraform init` and run `terraform plan` directly.

`YOTO_API_URL` and `YOTO_AUTH_URL` point the provider and `login` at another server, such as a fake in tests.

Releases are described in [RELEASING.md](RELEASING.md).

## License

[MPL-2.0](LICENSE).

"Yoto" is a trademark of Yoto Limited. This project uses the name only to say what it works with.
