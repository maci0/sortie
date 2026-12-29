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
  depart: 0,
  fleet: 0,
  zoom: 0,
  trail: 1,
  stars: 0,
  lamps: 0,
};

/** @type {Record<string, Pose>} */
export const poses = {
  hero: { ...base, tall: [15, 11], pitch: 14.5, sun: 3.4, sunYaw: 24, exposure: 9.6, lead: 0.31 },
  flight: { ...base, tall: [15, 14], camera: [-2.5, 4.8, 16], pitch: 12, sun: 17, sunYaw: 76, exposure: 9, lead: 0.965, leadTrail: 0.95, cover: 0.52 },
  fleet: { ...base, tall: [0, 0], camera: [0, 16.5, 32.5], pitch: -11, sun: 8, sunYaw: 32, cover: 0.27, exposure: 12, lead: 1.5, fleet: 1, zoom: 1 },
  runway: { ...base, tall: [0, 14], camera: [0, 0.13, 1.25], pitch: 12, sun: -5, sunYaw: 8, exposure: 60, saturation: 1.1, cover: 0.42, lead: 1.99, trail: 0, stars: 0.012, lamps: 1 },
};

/** Where on its loop the craft is for each command in the list. */
export const LEGS = [0.26, 0.47, 0.72, poses.flight.lead];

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
    // Exposure spans stops, so blend it as stops. Hold it back until the sun is down.
    exposure: a.exposure * (b.exposure / a.exposure) ** (k ** 4),
    saturation: mix(a.saturation, b.saturation),
    cover: mix(a.cover, b.cover),
    lead: mix(a.lead, b.lead),
    leadTrail: mix(a.leadTrail, b.leadTrail),
    depart: 0,
    fleet: mix(a.fleet, b.fleet),
    zoom: mix(a.zoom, b.zoom),
    // Flights are gone before the camera descends through them.
    trail: a.trail + (b.trail - a.trail) * Math.min(k * 4, 1),
    stars: mix(a.stars, b.stars),
    lamps: mix(a.lamps, b.lamps),
  };
}

/** Flights in the measured record, and the most the sky can draw. */
export const RECORD = 905;

/**
 * The camera position for a fleet of `count`: close in for one flight, further off for many.
 * @param {Pose} pose
 * @param {number} count
 */
export function standoff(pose, count) {
  const spread = (6 + 0.55 * Math.sqrt(count)) / (6 + 0.55 * Math.sqrt(RECORD));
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
