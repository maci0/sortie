# Project page

[maci0.github.io/sortie](https://maci0.github.io/sortie/) serves [`site/`](../../site) as-is (no build/deps); `.github/workflows/pages.yml` publishes on `site/` edits to `main`.

## Preview

```sh
python3 -m http.server -d site 8000
```

Modules/shaders fail on `file://`.

## Files

| Path | Contents |
|---|---|
| `index.html` | Text/commands; `data-pose` names view |
| `js/poses.js` | Camera, sun, clouds, fleet per view |
| `js/sky.js`, `shaders/` | WebGL2 renderer: atmosphere, clouds, flights, runway lights, film curve |
| `js/main.js` | Copy buttons, command-reactive flights, view scroll, quality tiers |
| `img/` | Wide/tall AVIF stills per view, `card.jpg` previews |
| `fonts/` | Anybody/B612 subsets + OFL licenses |

## Rules

- `internal/cli/site_test.go`: parses all `sortie` commands, checks profile count + replica limit, requires all referenced local files.
- 905 flights = [concurrency record](../labs/vm-benchmarks.md#grok-ultra-concurrency); update together.
- Timed startup frame picks one of six quality tiers; slowness steps down; stills fallback if no WebGL2, context loss, slow GPU, or reduced motion.
- After `js/poses.js`/shader edits, re-render stills via `Sky.render` (1920×1080 & 900×1600, 160 cloud steps, 48 accumulated frames) + `avifenc -q 58`.
- Keep 4 ~1-screen views (1 message each); link to detail rather than adding views/controls.
- Lint: `biome lint --error-on-warnings site`.
