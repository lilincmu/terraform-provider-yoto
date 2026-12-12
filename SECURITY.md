# Security Policy

## Reporting a vulnerability

Please report security issues privately, through GitHub's
[private vulnerability reporting](https://github.com/lilincmu/terraform-provider-yoto/security/advisories/new)
(the **Report a vulnerability** button on the repository's **Security** tab). Do not open a public issue
for them.

Include the provider version, what you did, and what you expected to happen. You should get a reply within
a week. Fixes go out in a new release; see [CHANGELOG.md](CHANGELOG.md).

## Supported versions

Only the latest release gets security fixes.

## Keep your credentials private

Never post any of these in an issue, pull request, discussion or gist, even in a private report:

- the contents of your credentials file (by default `~/.config/yoto/credentials.json`);
- access or refresh tokens, or `Authorization` headers;
- signed upload or download URLs;
- `TF_LOG` output that you have not checked and redacted.

If you think a token has leaked, delete the credentials file and run the provider binary's `login` subcommand
again to get new tokens.
