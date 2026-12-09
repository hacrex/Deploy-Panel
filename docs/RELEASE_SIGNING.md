# Release signing and SBOM (PRD F-X4)

Signed release artifacts and an SBOM are mandatory for v0.1. On every pushed tag
`v*`, `.github/workflows/release.yml` builds `dpd`, `dp-agent` and `dpctl` for
linux/amd64 and linux/arm64, then:

1. writes `dist/SHA256SUMS` over every binary,
2. generates an SPDX-JSON SBOM `dist/sbom.spdx.json` with syft (GitHub Action
   `anchore/sbom-action@v0`),
3. signs each binary, `SHA256SUMS` and the SBOM with cosign keyless signatures
   (Sigstore, GitHub OIDC) → `*.sigstore.json` bundles,
4. builds and pushes container images `ghcr.io/<owner>/deploypanel/dpd` and
   `ghcr.io/<owner>/deploypanel/dp-agent`, signs them with cosign, and attaches
   per-image SBOMs (`dist/sbom-image-dpd.spdx.json`,
   `dist/sbom-image-dp-agent.spdx.json`),
5. publishes everything under `dist/` to the GitHub release.

Image signatures live on the image references in ghcr.io (not as release assets);
verify them against the image digest.

## Tools

| Control | Tool | How |
|---------|------|-----|
| Signing | cosign (Sigstore) | keyless via GitHub OIDC (`id-token: write`); no long-lived signing key |
| SBOM | syft (via `anchore/sbom-action@v0`) | SPDX JSON |
| Publish | `gh release create` | `GH_TOKEN` = `github.token` |

## Local mirror (Makefile)

`make sign` — signs `dist/SHA256SUMS`, `dist/sbom.spdx.json` and each
`dist/*_linux_*` binary with cosign (needs cosign on PATH; artifacts under
`dist/` first).
`make sbom` — regenerates `dist/sbom.spdx.json` with syft.
`make sign-images` / `make sbom-images` — sign/SBOM the published images
(needs `REGISTRY` set; images must exist at that reference).

## Verifying a release

```sh
cosign verify-blob \
  --bundle dist/SHA256SUMS.sigstore.json \
  --certificate-identity https://github.com/<owner>/deploypanel/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  dist/SHA256SUMS
# then confirm each binary's hash is listed in SHA256SUMS

cosign verify-blob \
  --bundle dist/sbom.spdx.json.sigstore.json \
  --certificate-identity https://github.com/<owner>/deploypanel/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  dist/sbom.spdx.json

cosign verify ghcr.io/<owner>/deploypanel/dpd:v0.1.0
cosign verify ghcr.io/<owner>/deploypanel/dp-agent:v0.1.0
```

Replace `<owner>` with the GitHub org/user once the repository location is
chosen (the `github.com/OWNER/deploypanel` module path rename is tracked
separately and is not part of this flow).

## GitHub secrets to configure (agent 3)

Keyless binary signing needs no secret beyond the default `github.token`; the
workflow only needs the permissions already declared in release.yml
(`contents: write`, `id-token: write`, `packages: write`).

Container images need `packages: write` so `github.token` can push to
ghcr.io; if the default token lacks package scope for the target org, add a
classic PAT with `write:packages` as a repository secret (e.g. `GHCR_TOKEN` or
`CR_PAT`) and wire it into the `docker/login-action` step. No release runs
until that is reviewed — workflows are written but not yet run on GitHub.
