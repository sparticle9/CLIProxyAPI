# Audio overlay releases

The scheduled `sync-upstream.yml` workflow merges the upstream `main` branch into
this fork's `main`. It checks the latest stable upstream release and the fixed
`feat/audio-transcription-v8.1.13` patch branch, then dispatches
`overlay-candidate.yml` when their commits or the build workflow differ from the
last published image. The current patch-series base is `v8.1.13`; if the patch
branch is rebased onto a different upstream base, update `patch_base_ref` in the
sync workflow as part of the same change.

The candidate workflow pins both commits, replays the ordered patches, runs the
focused race tests, builds native AMD64 and ARM64 images with separate caches,
checks the binary version on both architectures, and retains artifacts for 14
days by default. Only after those jobs pass does it promote those same image
archives to `ghcr.io/sparticle9/cli-proxy-api:<upstream>-audio.<revision>` and
verify the multi-architecture manifest. It does not publish a `latest` tag or
deploy to a server. Pin the version or, for stronger immutability, the manifest
digest shown in the workflow summary.

A failure creates or updates a GitHub issue when GitHub's issue API is available.
The same upstream, patch head and build workflow are not automatically retried
after a failed run; inspect the issue and choose a new revision for a manual run
or correct the patch/workflow before the next schedule. A partly published
revision is never overwritten. Registry lookup errors stop the workflow rather
than being treated as proof that a tag is unused. GitHub can disable scheduled
workflows after 60 days without repository activity; check the Actions page if a
schedule stops. GitHub issue email delivery depends on notification settings.

For fork-owned commits, use the `sparticle9` Git author and committer identity.
GitHub authentication and Git commit identity are separate settings. In a
shared clone with multiple remotes, set `user.name=sparticle9` and
`user.email=201596840+sparticle9@users.noreply.github.com` in the public fork's
worktree-specific Git config rather than changing the private repository's
identity. Inspect both author and committer before pushing. Local hooks are not
transferred to a new clone, so configure and verify the identity there as well.
