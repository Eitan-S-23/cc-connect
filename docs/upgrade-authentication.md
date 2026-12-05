# GitHub update authentication

Open `/upgrade` and choose anonymous access or your GitHub token. The token
option opens a masked native form, restricted to a supported private chat and
the verified administrator. Submit validates access to the configured release
repository before saving. A failed check leaves the previous setting intact.

`/upgrade auth anonymous` and `/upgrade auth clear` remove the saved token and
use anonymous requests. Environment GitHub tokens are not implicitly used.
`/upgrade check` checks; `/upgrade confirm` installs through the existing updater
and requests restart. The CLI update command uses the same configured data
directory. Authentication is shared by projects in that daemon.

The credential lives in `data_dir/credentials/github-update.json`, outside
config exports and normal message/model processing. Unix permissions are 0700
for the credential directory and 0600 for files. Windows uses a protected DACL
for the process user, SYSTEM and administrators. This is access-controlled
storage, not encryption against the operating-system account. Never paste a
token into a regular chat command, log, issue or public configuration.

Authorization is sent only to HTTPS GitHub API paths for the selected release
repository. Archive redirects/CDNs/mirrors receive no token or signed referrer.
The repository, exact release, archive validation and SHA-256 checks remain
mandatory. Changing authentication does not change the release channel.
