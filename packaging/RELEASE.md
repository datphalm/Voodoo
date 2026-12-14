Choose the archive for your computer.

- **macOS** — `voodoo-darwin-arm64.tar.gz` (Apple silicon) or `voodoo-darwin-amd64.tar.gz` (Intel)
- **Linux x64** — `voodoo-linux-amd64.tar.gz`
- **Windows x64** — `voodoo-windows-amd64.zip`

Each archive contains the CLI, the Android, audio, fsclip and sysmon drivers, and third-party notices. Windows audio needs WASAPI. Android needs ADB and an authorized device. Download the source archive separately for example mods and demos.

Compare the SHA-256 of your download with its exact entry in `SHA256SUMS`. You can also review and run `install.sh` or `install.ps1` from this release. Pass the release tag to `--version` to pin the download. The scripts check the archive and all five binaries before replacing files they manage.

Run `voodoo version` and `voodoo doctor` before attaching to an app. Use a disposable profile and review the rollback limits in `DISCLAIMER.md`. Windows executables are unsigned and may trigger SmartScreen. Verify the source and checksum before deciding whether to proceed.
