# Release workflow

Tags publish the `omixoro` package to GitHub Releases; the `release` branch, which Omarchy
installs the plugin from, follows them ([ADR-0007](adr/0007-release-branch.md)).

## Configure publication

1. Create a GitHub environment named `release` with a required reviewer and no administrator
   bypass; a sole maintainer leaves **Prevent self-review** unchecked. Restrict it to a **Tag**
   rule matching `v*` and no branch rule. Do this before pushing a tag: a workflow referencing a
   missing environment creates it unprotected.
2. Generate the signing key once, in a private directory outside version control, and commit
   only the public key. Keep a secure backup; every release uses the same key.

   ```sh
   umask 077
   openssl genpkey -algorithm ED25519 -out "$SIGNING_KEY"
   openssl pkey -in "$SIGNING_KEY" -pubout -out internal/update/release.pub
   gh secret set OMIHOMO_SIGNING_KEY --env release < "$SIGNING_KEY"
   ```

3. Generate the deploy key that moves `release`, and delete the private file afterwards; a lost
   key is replaced, not recovered.

   ```sh
   umask 077
   ssh-keygen -t ed25519 -N '' -C 'Omixoro release branch' -f "$DEPLOY_KEY"
   gh repo deploy-key add "$DEPLOY_KEY.pub" --allow-write --title 'release branch'
   gh secret set OMIHOMO_RELEASE_DEPLOY_KEY --env release < "$DEPLOY_KEY"
   ```

4. Give `release` a ruleset that restricts updates, creations and deletions and blocks force
   pushes, with **Deploy keys** as the only bypass. Pull requests target `next`.

Replacing the signing key needs a reviewed plugin update carrying the new public key and a newly
built updater, before any release signed with it. Never accept a key from release metadata. An
old checkout or binary keeps trusting the old key.

## Publish a version

Complete the [manual cutover test](../tests/README.md) and a security review first: the root
service's privileges, the owner-only socket, private subscription state, the dependency scan,
and the installer and signing key. Then, from a clean `next` that matches `origin/next`:

```sh
mise run release 1.2.3
```

CI loads the widget on the latest stable Omarchy tag and the edge branch; the manual test covers
the popups on a real stable install. The task refuses a release whose widget changed since the
last one without new screenshots or a `Screenshots:` rationale. CI opens a draft release from
[release-notes-template.md](release-notes-template.md) before the `release` approval gate; edit
the draft before approving the deployment, or publication fails if the draft still matches the
template. After approval, CI signs, uploads to the draft, publishes, then fast-forwards `release`
to the tag. If CI fails before approval, nothing is published: fix it on `next`, delete the tag
locally and on `origin`, and run the task again.

Published assets are immutable: reruns compare bytes and fail on differences. Prefer rerunning
only failed jobs, since Arch's rolling build environment can change package metadata. Release
changed contents under a new version.
