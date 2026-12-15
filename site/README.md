# Voodoo playground

Open [docs/index.html](../docs/index.html) from disk. The same files work at a project URL without a runtime build step, third-party scripts, fonts, analytics or a live Voodoo session.

| Page | Contents |
| --- | --- |
| [Home](../docs/index.html) | A playable Sunskipper preview, rule builder, Windows launchers and architecture explorer |
| [Gallery](../docs/gallery.html) | All mod manifests, filterable by app and capability. Link directly with a fragment like `gallery.html#window-portal`. |
| [Developer guide](../docs/reference.html) | Build instructions, walkthroughs, 11 local fixture recipes, downloadable trace and benchmark chart |

While the game has focus, press **Space** to jump, **R** to rewind and **P** to pause or resume. After a crash or while paused, **Save card** downloads a 1200 × 900 PNG of the game, distance, completed rewinds and current settings. The image is generated in the browser. **Reset** clears the run and its rewind count.

For the rule builder, open `index.html?sample=12&budget=16#studio` on a web server. Only single integers from 1 to 64 are accepted. **Copy link** creates a URL with those two settings. The offline version provides the equivalent CLI command without copying the local path.

## Refresh after changing source data

Use Node 24 or later from the repository root.

```sh
node site/refresh.js
node --test site/site.test.js site/play.test.js
go test -count=1 ./internal/bench
```

The refresh step extracts the original [game fixture](../mods/dino-multiverse/fixture/dino.html) into `docs/runner.js`. The controls and bounded rewind history live in `docs/play.js`. The browser preview never loads an app adapter. When changing the fixture, keep its two script sections and drawing functions in sync with the extractor. Check the generated diff before committing.

The same command rebuilds the gallery from the single-line `id`, `name`, `description`, `targets` and `capabilities` fields in each `mods/<id>/mod.toml` header. It refreshes the first CLI table from [the benchmark report](../benchmarks/RESULTS.md) in `docs/reference.html`. Commit generated files and source edits together. Keep the web frame rule and [CLI example](../cmd/voodoo/demo.go) identical.

## Package and publish

To create the offline ZIP without a full release, use a new output directory.

```sh
python3 -B packaging/release.py --playground .artifacts-playground
```

Extract `playground.zip` and open `index.html`. The explicit file list in [release.py](../packaging/release.py) defines the standalone package. Update it when adding a browser asset. Check playback, the gallery, the setup tabs and the guide from the extracted directory.

For GitHub Pages, publish the contents of `docs/` or use the extracted playground as the artifact root. For branch deployment, select the reviewed branch and `/docs` under **Settings → Pages**. Keep `.nojekyll` so GitHub serves the static files directly. Verify the live pages before adding the public URL to the repository About section and README.
