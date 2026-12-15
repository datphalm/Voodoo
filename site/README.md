# Static site

Open [index.html](index.html) directly. To serve it with GitHub Pages, use the contents of this directory as the Pages artifact root. The runtime files are `index.html`, `app.js`, `styles.css`, `mark.svg` and [trace.json](trace.json). They work under a project URL or at a domain root without a build step or external assets.

The fixture selector renders local build and replay commands. It never launches a driver. Keep its options and the `fixtures` descriptions in `app.js` aligned with the [recipe directories](../examples/drivers/recipes/). The tests check each snippet against the committed manifest and driver build script.

The chart is a static snapshot of the first CLI table in [the benchmark report](../benchmarks/RESULTS.md). After a new measurement, run the following from the repository root with Node 22 or newer. Commit the updated report and page together.

```sh
node site/refresh.js
node --test site/site.test.js
```

To replace the four illustrations with recordings, edit their marked figures in the HTML. Include a descriptive image alternative or video controls and captions. Keep assets on the same origin to match the page’s content security policy.
