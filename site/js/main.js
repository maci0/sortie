// @ts-check
import { blend, frame, LEGS, poses, RECORD, standoff } from "./poses.js";
import { Sky } from "./sky.js";

const root = document.documentElement;
/** @param {string} selector */
const find = (selector) => /** @type {HTMLElement} */ (document.querySelector(selector));
const said = find("#said");

// Copy buttons

for (const button of document.querySelectorAll("[data-copy]")) {
  let timer = 0;
  button.addEventListener("click", async () => {
    const code = button.parentElement?.querySelector("code");
    if (!code) return;
    const text = code.textContent ?? "";
    try {
      await navigator.clipboard.writeText(text);
      button.textContent = "Copied";
      said.textContent = `Copied: ${text}`;
    } catch {
      getSelection()?.selectAllChildren(code);
      button.textContent = "Selected";
      said.textContent = "The browser blocked copying. The command is selected.";
    }
    clearTimeout(timer);
    timer = setTimeout(() => {
      button.textContent = "Copy";
    }, 1800);
  });
}

// Sky

/** Pixel budget, cloud resolution and march steps, best first. */
const TIERS = [
  { pixels: 3.2e6, cloud: 0.5, steps: 96 },
  { pixels: 2.1e6, cloud: 0.45, steps: 84 },
  { pixels: 1.4e6, cloud: 0.42, steps: 68 },
  { pixels: 0.9e6, cloud: 0.4, steps: 54 },
  { pixels: 0.55e6, cloud: 0.4, steps: 44 },
  { pixels: 0.5e6, cloud: 0.32, steps: 34 },
];
const SLOW = 26;
const UNUSABLE = 60;
/** Share of the window left to scroll when the next scene is fully posed. `data-early` overrides it. */
const EARLY = 0.45;
/** Share of a 60 Hz frame the sky may take when a quality level is first chosen. */
const BUDGET = 11;
/** Seconds a takeoff lasts. */
const TAKEOFF = 5.5;
const PROBE = { width: 640, height: 360, cloud: 0.4, steps: 44 };

/** @param {number} x @param {number} low @param {number} high */
const clamp = (x, low, high) => Math.min(Math.max(x, low), high);

function useStills() {
  root.classList.remove("live");
  root.classList.add("still");
}

/** @param {number} pixels @param {{ cloud: number, steps: number }} tier */
const cost = (pixels, { cloud, steps }) => pixels * cloud * cloud * steps;

/**
 * Times tiny frames before asking for big ones: a full-quality first frame can hang a weak GPU.
 * @param {Sky} sky
 * @param {number} pixels most device pixels the window can use
 * @returns {Promise<number>} index into TIERS, or -1 when stills are the better choice
 */
async function chooseTier(sky, pixels) {
  sky.cloudScale = PROBE.cloud;
  sky.steps = PROBE.steps;
  sky.resize(PROBE.width, PROBE.height);
  sky.render(poses.hero, 1, 40, true);
  if ((await sky.drain(400)) === Infinity) return -1;
  let each = Infinity;
  for (let batch = 1; batch <= 64; batch *= 2) {
    for (let i = 0; i < batch; i++) sky.render(poses.hero, 1, 40, true);
    const took = await sky.drain(400);
    // The best reading counts: early ones include shader warm-up and an idle clock.
    each = Math.min(each, took / batch);
    if (took > 22 && batch > 2) break;
  }
  const unit = each / cost(PROBE.width * PROBE.height, PROBE);
  const tier = TIERS.findIndex((t) => unit * cost(Math.min(t.pixels, pixels), t) < BUDGET);
  if (tier >= 0) return tier;
  const lowest = TIERS[TIERS.length - 1];
  return unit * cost(Math.min(lowest.pixels, pixels), lowest) < SLOW ? TIERS.length - 1 : -1;
}

async function fly() {
  const canvas = /** @type {HTMLCanvasElement} */ (find("#sky"));
  const pause = /** @type {HTMLButtonElement} */ (find("#pause"));
  const sky = await Sky.create(canvas, new URL("../shaders/", import.meta.url).href);
  const density = Math.min(devicePixelRatio, 2);
  let tier = await chooseTier(sky, canvas.clientWidth * canvas.clientHeight * density * density);
  if (tier < 0) {
    useStills();
    return;
  }
  let running = true;
  let stopped = false;

  canvas.addEventListener("webglcontextlost", () => {
    stopped = true;
    pause.hidden = true;
    useStills();
  });

  const fit = () => {
    const width = canvas.clientWidth;
    const height = canvas.clientHeight;
    const scale = Math.min(devicePixelRatio, 2, Math.sqrt(TIERS[tier].pixels / (width * height)));
    canvas.dataset.tier = String(tier);
    sky.cloudScale = TIERS[tier].cloud;
    sky.steps = TIERS[tier].steps;
    sky.resize(Math.round(width * scale), Math.round(height * scale));
  };

  /** @type {{ from: number, to: number, early: number, name: string }[]} */
  let stops = [];
  const survey = () => {
    stops = [.../** @type {NodeListOf<HTMLElement>} */ (document.querySelectorAll("[data-pose]"))].map((element) => {
      const box = element.getBoundingClientRect();
      const top = box.top + scrollY;
      // A scene holds its pose while it fills the window. A short one is posed when centred.
      const spare = box.height - innerHeight;
      const from = Math.max(0, spare > 0 ? top : top + spare / 2);
      const { pose = "hero", early = EARLY } = element.dataset;
      return { from, to: from + Math.max(spare, 0), early: Number(early), name: pose };
    });
  };

  /** @param {number} y */
  const poseAt = (y) => {
    const i = clamp(stops.findLastIndex((stop) => stop.from <= y), 0, stops.length - 1);
    const a = stops[i];
    const b = stops[Math.min(i + 1, stops.length - 1)];
    // Arrive early, so the next words come up over their own sky and not the last one.
    const span = Math.max(b.from - a.to, 1);
    const t = clamp((y - a.to) / Math.max(span - innerHeight * b.early, span * 0.4), 0, 1);
    const pose = blend(poses[a.name], poses[b.name], t);
    // The craft flies its loop as the commands scroll in, and is down when they are in place.
    if (b.name === "flight") pose.lead = poses[a.name].lead + (poses[b.name].lead - poses[a.name].lead) * clamp((y - a.to) / span, 0, 1);
    return { pose, near: t < 0.45 ? a.name : b.name };
  };

  new ResizeObserver(() => {
    fit();
    survey();
  }).observe(document.body);
  fit();
  survey();

  // Pointing at a command, focusing it or tapping it flies the craft to that leg of the loop.
  const list = find(".steps");
  const rows = [...list.children];
  const home = LEGS.length - 1;
  let leg = home;
  let flown = 0;
  let speed = 0;
  let goal = 0;
  let wake = 0;
  /** @param {number} next */
  const head = (next) => {
    if (next === leg) return;
    leg = next;
    // Always forward: round again when that leg is already behind.
    goal = LEGS[leg] - LEGS[home];
    goal += Math.ceil(flown - goal - 0.02);
  };
  rows.forEach((row, i) => {
    for (const type of ["pointerenter", "focusin", "click"]) row.addEventListener(type, () => head(i));
  });
  list.addEventListener("pointerleave", (event) => {
    if (event.pointerType === "mouse") head(home);
  });
  list.addEventListener("focusout", (event) => {
    if (!list.contains(/** @type {Node | null} */ (event.relatedTarget))) head(home);
  });

  // Copying the last command sends a craft off the runway.
  let airborne = Infinity;
  find("#land [data-copy]").addEventListener("click", () => {
    if (running) airborne = 0;
  });

  let y = scrollY;
  let count = 1;
  let clock = 0;
  let lap = 0;
  let last = 0;
  let frames = 0;
  let spent = 0;

  /** @param {number} now */
  const tick = (now) => {
    if (stopped) return;
    requestAnimationFrame(tick);
    const gap = last ? now - last : 16;
    last = now;
    const dt = Math.min(gap, 50) / 1000;

    // Step down a tier when frames run long. Long gaps are a hidden tab, not a slow GPU.
    if (gap < 400) {
      frames++;
      spent += gap;
    }
    if (frames === 45) {
      const mean = spent / frames;
      frames = 0;
      spent = 0;
      if (mean > SLOW && tier < TIERS.length - 1) {
        tier++;
        fit();
      } else if (mean > UNUSABLE) {
        stopped = true;
        pause.hidden = true;
        useStills();
        return;
      }
    }

    const settled = Math.abs(scrollY - y) < 0.5;
    if (!running && settled) return;
    y = settled ? scrollY : y + (scrollY - y) * (1 - Math.exp(-dt * 7));
    if (running) clock += dt;

    const { pose: target, near } = poseAt(y);
    const pose = { ...target, camera: [...target.camera] };
    const wanted = near === "hero" || near === "flight" ? 1 : RECORD;
    count = Math.abs(wanted - count) < 0.02 ? wanted : count + (wanted - count) * (1 - Math.exp(-dt * 3.2));

    // The first craft climbs out of the cloud as the page opens, then creeps on.
    const opening = 1 - Math.exp(-clock * 1.5);
    pose.lead = pose.lead * (y > 1 ? 1 : opening) + 0.05 * (1 - Math.exp(-clock / 40)) * (1 - clamp(y / innerHeight, 0, 1));
    lap = (lap + dt * 0.026 * (running ? 1 : 0)) % 1;

    if (near !== "flight") head(home);
    speed += (9 * (goal - flown) - 6 * speed) * dt;
    flown += speed * dt;
    const nose = pose.lead + flown;
    // The contrail of a finished lap closes up behind the craft.
    wake += (Math.floor(nose) - wake) * (1 - Math.exp(-dt * 3));
    if (pose.fleet > 0) {
      pose.lead = (nose + lap * pose.fleet) % 1;
    } else {
      pose.lead = nose;
      pose.leadTrail = clamp(nose - wake, 0, pose.leadTrail);
    }
    if (flown >= 1 && wake > 0.99) {
      flown--;
      goal--;
      wake--;
    }
    const at = nose % 1;
    const lit = near !== "flight" ? -1 : at < 0.38 ? 0 : at < 0.6 ? 1 : at < 0.86 ? 2 : 3;
    rows.forEach((row, i) => {
      row.classList.toggle("lit", i === lit);
    });

    airborne = near === "runway" ? airborne + dt / TAKEOFF : Infinity;
    if (airborne < 1.2) {
      pose.depart = 1;
      pose.lead = airborne;
      pose.leadTrail = 0.5;
      pose.trail = clamp((1.2 - airborne) * 3, 0, 1) * clamp(pose.lamps * 5 - 4, 0, 1);
    }

    pose.camera = standoff(pose, count);

    // Circle the fleet slowly.
    const turn = Math.sin(clock * 0.06) * 0.16 * pose.fleet;
    const [cx, cy, cz] = pose.camera;
    pose.camera = [cx * Math.cos(turn) + cz * Math.sin(turn), cy, cz * Math.cos(turn) - cx * Math.sin(turn)];
    pose.yaw -= (turn * 180) / Math.PI;

    sky.render(frame(pose, canvas.width / canvas.height), count, clock + 40);
    root.classList.add("live");
  };
  requestAnimationFrame(tick);

  pause.hidden = false;
  pause.addEventListener("click", () => {
    running = !running;
    pause.setAttribute("aria-pressed", String(!running));
    pause.textContent = running ? "Pause the sky" : "Resume the sky";
  });
}

if (matchMedia("(prefers-reduced-motion: reduce)").matches) {
  useStills();
} else {
  fly().catch((error) => {
    console.warn("Showing stills instead of the live sky.", error);
    useStills();
  });
}
