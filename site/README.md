# Voodoo playground

Open [docs/index.html](../docs/index.html) from disk. The same files work at a project URL without a runtime build step, third-party scripts, fonts, analytics or a live Voodoo session.

| Page | Contents |
| --- | --- |
| [Home](../docs/index.html) | Rift in Blender, Gravity, Scene Director’s drawing editor, four Windows recordings and launchers, Video Shelf, rule builder and architecture explorer |
| [Gallery](../docs/gallery.html) | All mod manifests, filterable by app and capability. Link directly with a fragment like `gallery.html#window-portal`. |
| [Developer guide](../docs/reference.html) | Build instructions, walkthroughs, 11 local fixture recipes, downloadable trace and benchmark chart |

[Video Shelf in English or Vietnamese](../docs/media/README.md#video-shelf). Switch narration below the player to keep your position. Open captions are part of each cut. The original clips are silent. They load on demand and never start an app. The repository README also includes animated WebP excerpts. The ZIP uses still posters for the four original clips and includes motion controls for the Rift and Gravity captures. Every gallery entry includes the manifest as escaped text. Video Shelf and Scene Director include their JavaScript for review. The gallery never executes a mod.

The [interactive Rift experiment](../examples/rift/) is built separately with Go and Python. The static site includes the Blender recording and launcher instructions.

For the rule builder, open `index.html?sample=12&budget=16#studio` on a web server. Only single integers from 1 to 64 are accepted. **Copy link** creates a URL with those two settings. The offline version provides the equivalent CLI command without copying the local path.

## Updating the README videos

GitHub shows a file page for MP4s. The play links in both root READMEs use jsDelivr to open these same project assets in a native player. The links pin a commit containing the media. After replacing a clip, push the new MP4s first, then update the commit hash after `Voodoo@` in both READMEs. Check playback and seeking before merging. Keep the relative file links in [the media guide](../docs/media/README.md) as a fallback. The static site and offline ZIP never request the CDN.

## Refresh after changing source data

Use Node 24 or later from the repository root.

```sh
node site/refresh.js
node --test site/site.test.js site/media.test.js
go test -count=1 ./internal/bench
```

The command rebuilds the gallery from the single-line `id`, `name`, `description`, `targets` and `capabilities` fields in each `mods/<id>/mod.toml` header. It refreshes the first CLI table from [the benchmark report](../benchmarks/RESULTS.md) in `docs/reference.html`. Commit generated files and source edits together. Keep the web frame rule and [CLI example](../cmd/voodoo/demo.go) identical.

## Package and publish

To create the offline ZIP without a full release, use a new output directory.

```sh
python3 -B packaging/release.py --playground .artifacts-playground
```

Extract `playground.zip` and open `index.html`. The explicit file list in [release.py](../packaging/release.py) defines the standalone package. Update it when adding a browser asset. Check playback, the gallery, the setup tabs and the guide from the extracted directory.

For GitHub Pages, publish the contents of `docs/` or use the extracted playground as the artifact root. For branch deployment, select the reviewed branch and `/docs` under **Settings → Pages**. Keep `.nojekyll` so GitHub serves the static files directly. Verify the live pages before adding the public URL to the repository About section and README.
