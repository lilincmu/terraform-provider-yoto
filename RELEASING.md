# Releasing

Releases are built by [GoReleaser](https://goreleaser.com) from `.goreleaser.yml` when a `v*` tag is pushed
(`.github/workflows/release.yml`). The Terraform Registry picks up each GitHub release through a webhook.

## One-time setup

1. **Create a GPG signing key.** The registry needs an RSA or DSA key; it rejects the default ECC type.

   ```sh
   gpg --full-generate-key          # choose "RSA and RSA", 4096 bits, and set a passphrase
   gpg --list-secret-keys --keyid-format=long
   ```

2. **Add two repository secrets** (Settings → Secrets and variables → Actions):
   - `GPG_PRIVATE_KEY`: the output of `gpg --armor --export-secret-keys <KEY_ID>`
   - `PASSPHRASE`: the key's passphrase

3. **Add the public key to the registry.** Sign in to [registry.terraform.io](https://registry.terraform.io) with
   GitHub, open User Settings → Signing Keys, choose the `lilincmu` namespace and paste the output of
   `gpg --armor --export <KEY_ID>`.

4. **Publish the provider.** In the registry, choose Publish → Provider and pick this repository. That installs
   the webhook, so later tags publish automatically.

Keep a backup of the private key somewhere safe. Rotating it means adding the new public key to the registry
before the next release.

## Each release

1. Regenerate the docs and make sure the tree is clean: `make generate && git status`. The registry shows the docs
   from the tagged commit.
2. Run `make vet test`.
3. Tag and push. Use `0.x` versions while the schema may still change, and never create a branch with the same
   name as a tag.

   ```sh
   git tag v0.1.0
   git push origin v0.1.0
   ```

4. Watch the Release workflow. It builds the zips for each platform, the `SHA256SUMS` file, its detached `.sig`
   signature and the `manifest.json` (from `terraform-registry-manifest.json`, protocol 6.0).

To check the GoReleaser config locally without signing or publishing:

```sh
goreleaser check
goreleaser release --snapshot --clean --skip=sign
```

## Repository settings (set once the public repository exists)

These are GitHub settings, not files, so they are listed here to apply by hand (or with the `gh` commands shown).

- **Description:** `Unofficial Terraform provider for Yoto Make Your Own cards (not affiliated with Yoto)`
- **Website:** `https://registry.terraform.io/providers/lilincmu/yoto/latest/docs` (after the first release is
  published)
- **Topics:** `terraform`, `terraform-provider`, `yoto`
- **Social preview:** none. Don't use a Yoto logo anywhere.

```sh
gh repo edit lilincmu/terraform-provider-yoto \
  --description "Unofficial Terraform provider for Yoto Make Your Own cards (not affiliated with Yoto)" \
  --add-topic terraform --add-topic terraform-provider --add-topic yoto
gh repo edit lilincmu/terraform-provider-yoto \
  --homepage "https://registry.terraform.io/providers/lilincmu/yoto/latest/docs"   # after the first release
```

Under Settings → Code security, turn on (all free on public repositories):

- Dependabot alerts and Dependabot security updates (version updates are configured in `.github/dependabot.yml`)
- Secret scanning and push protection
- Private vulnerability reporting

Under Settings → Rules (or Branches), protect `main`:

- Require a pull request before merging.
- Require status checks to pass: `Build`, `Generate`, and the `Tests: Terraform … on …` jobs from
  `.github/workflows/test.yml`. The check names include the matrix values literally (for example
  `Tests: Terraform 1.17.* on windows-latest`), so update the required list whenever the matrix changes.
- Block force pushes and deletions.
