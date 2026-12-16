# Distribution

The existing `v1.0.0` tag predates these installers. Until a new release includes the archives, build from a checkout or test with a local distribution directory.

## Offline playground

Run `python3 -B packaging/release.py --playground .artifacts-playground` from the checkout to build only the web preview in a new directory. Extract `playground.zip` and open `index.html`. It includes the Scene Director drawing editor, a Video Shelf walkthrough in English and Vietnamese, all four original recordings, [media credits](../docs/media/README.md), the rule builder, catalog and developer guide. No executable or network is needed. Links to the GitHub repository need internet access.

## Install or remove a verified bundle

Review [install.sh](../scripts/install.sh) or [install.ps1](../scripts/install.ps1) before running it. A default install downloads the latest archive and `SHA256SUMS` from GitHub over HTTPS. The installer checks the archive and each of its nine executables against their individual entries. A checksum detects corrupt downloads. You still need to trust the release publisher and installer.

Preview the chosen URL and destination without downloading files.

```sh
sh scripts/install.sh --dry-run
```

```powershell
.\scripts\install.ps1 -DryRun
```

After publication, omit the dry-run flag to install. Pin a release with `--version` followed by its stable tag. Use `--uninstall` to remove only the files managed by this installer. Both scripts accept these flags. Close running instances before upgrading.

- **macOS and Linux** use `$HOME/.local/bin`. If needed, run `export PATH="$HOME/.local/bin:$PATH"` and add that line to your shell profile. The script leaves profiles untouched.
- **Windows x64** uses `%LOCALAPPDATA%\Programs\voodoo\bin`. The PowerShell script adds this directory to the user and current process PATH. A fresh sign-in refreshes other applications.
- **Custom destinations** use `--bin-dir` or `-BinDir` with an absolute path. This leaves PATH untouched. Specify the same destination to uninstall.

For offline installation, put the archive and matching `SHA256SUMS` in a directory you trust. From the project root, an example using a local `dist` directory is

```sh
sh scripts/install.sh --from "$PWD/dist" --bin-dir "$PWD/.artifacts/bin"
```

```powershell
.\scripts\install.ps1 -From "$PWD\dist" -BinDir "$PWD\.artifacts\bin"
```

The installer records hashes next to the binaries and refuses to replace unmanaged or changed files. It recognizes earlier five-command receipts during an upgrade or uninstall. A collision with an independently installed driver stops the upgrade. If an interrupted install leaves a lock or staging directory, first confirm no installer is active. Preserve any backups in that directory and check them against the original release before restoring them. Uninstall leaves application state, profiles and recovery journals in place.

## Check an installation

Run `voodoo doctor` for a terminal checklist, `voodoo doctor --human` to pipe that checklist or `voodoo doctor --json` for scripts. Redirection defaults to JSON. `voodoo doctor --out report.json` saves a redacted JSON report. A successful exit means the report was produced. Check the `status` of each entry in `checks` for `warn` or `error` and read its `fix` before using the affected feature.

The PATH check compares file identities so Windows short paths are accepted. The installer receipt covers the CLI and either four legacy or eight current drivers in the same directory. A match verifies local consistency. For provenance, check the original download against a trusted release. Source builds and package manager installs without these receipts show an idle check. Optional SDK runtimes and driver binaries are inspected without launching them.

Config and session data share the same directory. Doctor checks directory access without writing a probe file. It skips stored sessions and journal checks when the path is redirected or inaccessible. The Windows check uses the current account's effective access, and Unix checks ownership and mode 0700. Missing optional tools and a profile with no session data are normal on a fresh installation.

## Driver availability

All four archives contain the CLI and eight commands named `voodoo-driver-<name>`. The original drivers are `android`, `audio`, `fsclip` and `sysmon`. Audio and sysmon require Windows. Android requires a local ADB server and a device for device operations. File access is portable and clipboard access requires Windows.

The `native`, `gfx`, `vm` and `net` commands are standalone VDP adapters. Windows x64 live tests require the matching, separately built companion programs. From the same source revision, use [stage-driver-fixtures.ps1](../scripts/stage-driver-fixtures.ps1) to prepare the local tree. Point `VOODOO_DRIVER_DIR` at that tree before starting the sidecar. Keep it separate from the installer-managed bin directory. See [the driver examples](../examples/drivers/) for recipes.

## Build and validate packages

The [workflow](../.github/workflows/release.yml) requires CI and a stable tag matching the CLI version. It produces 36 direct binary downloads, four native bundles, the offline playground, third-party notices, installers, package manifests and `SHA256SUMS`. The source archive holds the example mods and demos.

For a local build, choose an empty destination path that does not yet exist. Pass the matching version of the checked-out CLI as the tag. The following example builds a distribution for inspection only.

```sh
python3 -B packaging/release.py --build v2.0.0 .artifacts-release
python3 -B packaging/release.py --verify-manifests v2.0.0 .artifacts-release
```

The full build writes `SHA256SUMS` and verifies all 45 assets. The release job repeats verification after generating the final checksum list with `sha256sum`. The verifier compares all five files in `package-manifests.zip` to the templates rendered with the requested tag and the verified archive hashes. It also compares the playground archive with the reviewed static files. Missing, duplicate and unexpected entries fail the check.

Use `--platform linux-amd64` in place of `--build v2.0.0` to build only the nine Linux commands. When all direct downloads and notices already exist, omit `--build` to package just those inputs. That mode leaves any existing checksum file alone. Regenerate it before verifying a repackaged distribution.

Run `python3 -B packaging/test_release.py` from the project root, or use `python -B packaging/test_release.py` on Windows. The suite uses Go and its cached module dependencies to cross-build every executable. It exercises the native install, VDP startup, available shells, bundle contents, checksums and rollback on installation errors in temporary directories.

Hosted CI runs portable tests and SDK conformance. The Windows-hosted job explicitly lists tests requiring the local companion toolchain. Run the full Windows checks locally with `./scripts/verify-drivers.ps1 -RaceChildren`.

The self-hosted `windows-fixtures` job requires all three conditions in [CI](../.github/workflows/ci.yml) to be true. The event must be `workflow_dispatch`, the ref must be `refs/heads/main`, and the boolean input `windows_fixtures` must be selected (default off). A push to `main` has event type `push`, so it skips this job, as do pull requests and release calls. To opt in, choose **Actions → CI → Run workflow**, select **main**, and check **Run the provisioned Windows fixture suite**. Restrict the dedicated `voodoo-fixtures` Windows x64 runner to trusted workflows and provision its toolchains and Go module cache in advance.

The files under [homebrew](homebrew/), [scoop](scoop/) and [winget](winget/) are templates. The workflow runs [release.py](release.py) against the compiled files and fills in the exact version and archive hashes in `package-manifests.zip`. Use that generated ZIP for review. Rebuilding or replacing a bundle invalidates its manifest hash.

Voodoo uses the [MIT license](../LICENSE). The offline playground and all four native bundles include the license. Native bundles include the Go and WebSocket licenses in `THIRD_PARTY_NOTICES.txt`. Preserve the notices when redistributing the files. Validate the rendered manifests against the published assets using the target package managers. The workflow publishes only to GitHub Releases.
