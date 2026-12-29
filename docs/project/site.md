# Project page

[maci0.github.io/sortie](https://maci0.github.io/sortie/) is served from [`site/`](../../site) as it is: no build step and no dependencies. `.github/workflows/pages.yml` publishes it when `site/` changes on `main`.

## Preview

```sh
python3 -m http.server -d site 8000
```

Modules and shaders do not load from `file://`.

## Files

| Path | Holds |
| --- | --- |
| `index.html` | All text and commands. `data-pose` on a section names its view |
| `js/poses.js` | Camera, sun, cloud cover and fleet for each view |
| `js/sky.js`, `shaders/` | The WebGL2 renderer: atmosphere, clouds, flights, runway lights and film curve |
| `js/main.js` | Copy buttons, flights that answer the commands, scrolling between views and quality tiers |
| `img/` | A wide and a tall AVIF still for each view, and `card.jpg` for link previews |
| `fonts/` | Subsets of Anybody and B612 with their OFL licences |

## Rules

- `internal/cli/site_test.go` parses every `sortie` command on the page, checks the profile count and replica limit it states, and requires every referenced local file.
- The 905 flights stand for the [measured concurrency record](../labs/vm-benchmarks.md#grok-ultra-concurrency). Change the page and that record together.
- At start-up a timed frame picks one of six quality tiers. A page that then runs slowly steps down a tier. The page shows the stills instead when WebGL2 is missing or its context is lost, when the GPU is too slow, or when the visitor prefers reduced motion.
- After changing a view in `js/poses.js`, or its shaders, replace its stills: render it with `Sky.render` at 1920×1080 and 900×1600, 160 cloud steps, 48 accumulated frames, then encode with `avifenc -q 58`.
- Keep it simple: four views of about one screen, one message each. Link to detail instead of adding a view or a control.
- Lint with `biome lint --error-on-warnings site`.
