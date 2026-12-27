// @ts-check
// Where the camera is and what it sees at each `data-pose` on the page.

/** @typedef {import("./sky.js").Pose} Pose */

/** @type {Pose} */
const base = {
  camera: [0, 3.7, 14],
  yaw: 0,
  pitch: 2,
  tall: [0, 0],
  fov: 50,
  sun: 4.5,
  sunYaw: 25,
  exposure: 11,
  saturation: 1.25,
  cover: 0.56,
  lead: 0.22,
  leadTrail: 0.6,
  fleet: 0,
  zoom: 0,
  trail: 1,
  stars: 0,
  lamps: 0,
};

/** @type {Record<string, Pose>} */
export const poses = {
  hero: { ...base, tall: [15, 11], pitch: 14.5, sun: 3.4, sunYaw: 24, exposure: 9.6, lead: 0.31 },
  launch: { ...base, tall: [18, 2], camera: [-2, 4.0, 15], pitch: 13, sun: 6, sunYaw: 38, lead: 0.4 },
  follow: { ...base, tall: [17, 2], camera: [-2.5, 4.4, 15.5], pitch: 13, sun: 10, sunYaw: 55, exposure: 9.5, lead: 0.57, leadTrail: 0.7 },
  collect: { ...base, tall: [17, 2], camera: [-2.5, 4.6, 15.5], pitch: 13, sun: 14, sunYaw: 68, exposure: 9, lead: 0.76, leadTrail: 0.85 },
  release: { ...base, tall: [15, 2], camera: [-2.5, 4.8, 16], pitch: 12, sun: 17, sunYaw: 76, exposure: 9, lead: 0.965, leadTrail: 0.95, cover: 0.52 },
  fleet: { ...base, tall: [14, -15], camera: [-2, 15, 20], yaw: -14, pitch: -24, sun: 15, sunYaw: 70, cover: 0.24, exposure: 10, lead: 1.4, fleet: 1, zoom: 1 },
  record: { ...base, tall: [0, 0], camera: [0, 16.5, 32.5], pitch: -11, sun: 8, sunYaw: 32, cover: 0.27, exposure: 12, lead: 1.5, fleet: 1 },
  cruise: { ...base, tall: [0, 14], camera: [0, 6, 24], pitch: 36, sun: 32, sunYaw: 150, exposure: 9.5, cover: 0.5, lead: 1.99, trail: 0 },
  high: { ...base, tall: [0, 16], camera: [0, 7, 24], pitch: 34, sun: 17, sunYaw: 118, exposure: 11, cover: 0.5, lead: 1.99, trail: 0 },
  evening: { ...base, tall: [0, 17], camera: [0, 9, 26], pitch: 21, sun: 2, sunYaw: 60, exposure: 13, cover: 0.55, lead: 1.99, trail: 0, stars: 0.02 },
  dusk: { ...base, tall: [0, 15], camera: [0, 4.2, 14], pitch: 17, sun: -4, sunYaw: 20, exposure: 38, saturation: 1, cover: 0.6, lead: 1.99, trail: 0, stars: 0.02 },
  runway: { ...base, tall: [0, 14], camera: [0, 0.13, 1.25], pitch: 12, sun: -5, sunYaw: 8, exposure: 60, saturation: 1.1, cover: 0.42, lead: 1.99, trail: 0, stars: 0.012, lamps: 1 },
};

/**
 * @param {Pose} a
 * @param {Pose} b
 * @param {number} t
 * @returns {Pose}
 */
export function blend(a, b, t) {
  const k = t * t * (3 - 2 * t);
  /** @param {number} x @param {number} y */
  const mix = (x, y) => x + (y - x) * k;
  return {
    camera: a.camera.map((v, i) => mix(v, b.camera[i])),
    yaw: mix(a.yaw, b.yaw),
    pitch: mix(a.pitch, b.pitch),
    tall: a.tall.map((v, i) => mix(v, b.tall[i])),
    fov: mix(a.fov, b.fov),
    sun: mix(a.sun, b.sun),
    sunYaw: mix(a.sunYaw, b.sunYaw),
    // Exposure spans stops, so blend it as stops.
    exposure: a.exposure * (b.exposure / a.exposure) ** k,
    saturation: mix(a.saturation, b.saturation),
    cover: mix(a.cover, b.cover),
    lead: mix(a.lead, b.lead),
    leadTrail: mix(a.leadTrail, b.leadTrail),
    fleet: mix(a.fleet, b.fleet),
    zoom: mix(a.zoom, b.zoom),
    trail: mix(a.trail, b.trail),
    stars: mix(a.stars, b.stars),
    lamps: mix(a.lamps, b.lamps),
  };
}

/**
 * The camera position for a fleet of `count`: close in for one flight, further off for many.
 * @param {Pose} pose
 * @param {number} count
 */
export function standoff(pose, count) {
  const spread = (6 + 0.55 * Math.sqrt(count)) / (6 + 0.55 * Math.sqrt(256));
  return pose.camera.map((v) => v * (1 + (spread - 1) * pose.zoom));
}

/**
 * Portrait windows need a taller view, turned to keep the subject inside the width.
 * @param {Pose} pose
 * @param {number} aspect width over height
 * @returns {Pose}
 */
export function frame(pose, aspect) {
  if (aspect >= 1.2) return pose;
  const share = Math.min((1.2 - aspect) / 0.6, 1);
  const half = Math.tan((pose.fov * Math.PI) / 360) * Math.min(1.2 / aspect, 1.75);
  return {
    ...pose,
    yaw: pose.yaw + pose.tall[0] * share,
    pitch: pose.pitch + pose.tall[1] * share,
    fov: (Math.atan(half) * 360) / Math.PI,
  };
}
