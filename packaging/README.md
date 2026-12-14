# Distribution

The existing `v1.0.0` tag predates these installers. Until a new release includes the archives, build from a checkout or test with a local distribution directory.

## Install or remove a verified bundle

Review [install.sh](../scripts/install.sh) or [install.ps1](../scripts/install.ps1) before running it. A default install downloads the latest archive and `SHA256SUMS` from GitHub over HTTPS. The installer checks both the archive and the five executables against their individual entries. A checksum detects corrupt downloads. You still need to trust the release publisher and installer.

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

The installer records hashes next to the binaries and refuses to replace unmanaged or changed files. If an interrupted install leaves a lock or staging directory, first confirm no installer is active. Preserve any backups in that directory and check them against the original release before restoring them. Uninstall leaves application state, profiles and recovery journals in place.

## Build and validate packages

The [workflow](../.github/workflows/release.yml) requires CI and a stable tag matching the CLI version. It produces 20 direct binary downloads, four bundles, third-party notices, installers, package manifests and `SHA256SUMS`. The source archive holds the example mods and demos.

Run `python3 -B packaging/test_release.py` from the project root, or use `python -B packaging/test_release.py` on Windows. Tests build offline fixtures in temporary directories. They exercise the available shells, bundle contents, checksums and rollback on installation errors.

The files under [homebrew](homebrew/), [scoop](scoop/) and [winget](winget/) are templates. The workflow runs [release.py](release.py) against the compiled files and fills in the exact version and archive hashes in `package-manifests.zip`. Use that generated ZIP for review. Rebuilding or replacing a bundle invalidates its manifest hash.

Before submission, confirm the project's license and redistribution rights with the maintainer. This checkout has no project license file. Validate the rendered manifests against the published assets using the target package managers. The workflow publishes only to GitHub Releases.
