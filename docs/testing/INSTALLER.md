# Installer integrity contract

`site/install.sh` verifies the downloaded release archive **before** extraction, replacement of an existing installation or execution of the downloaded binary. The default requires `awk` and either `sha256sum` or `shasum`. If the tools are unavailable, install a SHA-256 utility first, then retry. The old `TUBO_VERIFY_CHECKSUM=0` environment setting no longer disables verification. Only `--no-verify` explicitly skips it and prints a warning; this is unsafe for routine installation.

The [release workflow](../../.github/workflows/release.yml) produces `SHA256SUMS.txt` with one record per archive: 64 hexadecimal characters, two ASCII spaces, and the filename. The installer requires a well-formed manifest and exactly one literal match for `tubo_<version>_<os>_<arch>.tar.gz`. Missing, duplicate (including identical), malformed or mismatched checksums abort the installation. The installer hashes the archive it downloaded, never a path provided by the manifest.

A checksum from the same release detects corruption and archive mix-ups. It is **not** independent proof of publisher identity and does not authenticate the installer script itself.

## Publisher provenance (new releases only)

The release workflow checks out the commit of the triggering tag and attests the four archives and checksum manifest with GitHub Actions build provenance before publishing. For manual runs select the matching tag as the workflow ref. Preparation checks the event commit and retains the original tag object. Publication rechecks that exact object before release creation and asset upload; missing or moved tags stop the workflow. These checks are not atomic with publication: protect release tags against update and deletion. Releases built before this change do not gain attestations retroactively. No signing key is distributed to the installer.

Before extracting a downloaded archive, verify it separately using a trusted GitHub CLI, the intended tag and the original filename. For example, after setting `TAG` and `ARCHIVE`:

```bash
gh attestation verify "$ARCHIVE" --repo origama/tubo \
  --signer-workflow origama/tubo/.github/workflows/release.yml \
  --source-ref "refs/tags/$TAG" --deny-self-hosted-runners
```

If provenance is required, stop on verification failure or a missing attestation. This is separate from the one-line installer, which checks only the manifest. The release gate also enforces [bootstrap validity](../runbooks/PUBLIC_BOOTSTRAP.md).

## Offline verification

Run `./tests/contracts/install.sh` from the repository root. The Bash fixture needs Python 3, `tar`, `gzip`, and at least one supported checksum utility. It runs the installer with a temporary home, destination and restricted tool path, substitutes a local release for `curl`, and checks each available digest utility separately. Failure cases must leave the existing destination unchanged and perform neither extraction nor execution. No network or existing Tubo installation is used.
