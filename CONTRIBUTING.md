# Contributing to Voodoo

A good first contribution is a small example that someone else can reproduce, or a fix for a step that confused you. Include what you expected to see, what actually happened and how you checked the change.

## Get a working baseline

Open [docs/index.html](docs/index.html) from a local checkout to try the playground without installing tools. To run the Go example from the repository root, use Go 1.27.

```sh
go run ./cmd/voodoo demo
go run ./cmd/voodoo demo --sample 16 --budget 16 --out frame-budget
go run ./cmd/voodoo verify frame-budget
```

Choose a new directory for the second command. Open its `mod.toml` to see the predicate and the event that gets forwarded. At the threshold, only the middle dispatch should publish an alert. The demo does not need Chrome, Python, a running sidecar or an AI client. Keep the generated directory out of unrelated commits.

## Share a mod

1. Describe a single visible effect. Use a self-contained fixture, synthetic data and applications you control. Get consent from everyone in a collaborative demo.
2. Include a manifest under `mods/<id>/mod.toml` with a matching lowercase directory and ID. Give the mod a name, description, version, target apps and only the capabilities it uses. See [Window Portal](mods/window-portal/mod.toml) for a declarative example.
3. Document the supported OS, dependencies, expected output, how to stop the mod and which effects can persist. Include a test for cleanup. A short recording is welcome if it contains no private content.
4. Review the package files before updating a lock. Check the package using `voodoo verify` and regenerate the [catalog](site/README.md) with `node site/refresh.js`. Check the result in `docs/gallery.html`.

For a new integration, start with the [driver walkthrough](docs/WRITING_A_DRIVER.md). For a docs-only change, a before and after screenshot or the result of following the edited instructions is useful.

## Test the parts you changed

| Area | Checks from the repo root |
| --- | --- |
| CLI and package output | `go test ./cmd/voodoo ./internal/pkgmgr` |
| Playground and gallery | `node --test site/site.test.js site/play.test.js` and `go test -count=1 ./internal/bench` |
| Python SDK | `python -B -E -S -m unittest discover -s sdk/vdp/python` |
| Distribution | `python -B packaging/test_release.py` |
| Go modules and formatting | `go mod verify`, `go vet ./...` and `gofmt` on edited Go files |

Use Node 24+ for the JavaScript checks and Python 3.10+ for Python examples. On systems that call Python 3 `python3`, substitute that name. See [CI](.github/workflows/ci.yml) for the platform matrix and [local demos](docs/LOCAL_DEMOS.md) for the optional Windows toolchains.

## Open a pull request

Explain the user-visible result and list the checks you actually ran. Mention skipped platforms, new permissions and cleanup behavior. Keep changes focused and exclude generated executables, private configuration, tokens, traces and sessions. Review [trust boundaries](SECURITY.md) and [rollback limits](DISCLAIMER.md) before sharing examples. Keep sensitive security reports out of public issues.

Only submit work you have permission to share. This repository currently has no project license. Check with the maintainer before redistributing the project.
