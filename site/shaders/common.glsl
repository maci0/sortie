// Distances are kilometres. The planet is a paraboloid around the launch site: altitude is
// y + |xz|^2 / 2R, which keeps ray and shell intersections exact in 32-bit floats.
const float PI = 3.14159265;
const float PLANET = 6360.0;

float altitudeAt(vec3 p) {
  return p.y + dot(p.xz, p.xz) / (2.0 * PLANET);
}

// Roots of altitude(origin + t * dir) == height. x > y when the ray never gets there.
vec2 shell(vec3 origin, vec3 dir, float height) {
  float a = max(dot(dir.xz, dir.xz) / (2.0 * PLANET), 1e-9);
  float b = dir.y + dot(origin.xz, dir.xz) / PLANET;
  float c = altitudeAt(origin) - height;
  float disc = b * b - 4.0 * a * c;
  if (disc < 0.0) return vec2(1.0, -1.0);
  float q = -0.5 * (b + (b < 0.0 ? -1.0 : 1.0) * sqrt(disc));
  float t0 = q / a;
  float t1 = abs(q) < 1e-9 ? 0.0 : c / q;
  return vec2(min(t0, t1), max(t0, t1));
}

float horizonDip(float altitude) {
  return sqrt(2.0 * max(altitude, 0.001) / PLANET);
}

// The sky table stores azimuth from the sun on x and elevation from the horizon on y,
// both squared so texels gather around the sun and the horizon.
vec2 skyUv(vec3 dir, vec3 sun, float altitude) {
  vec2 flatDir = normalize(dir.xz + vec2(1e-6, 0.0));
  vec2 flatSun = normalize(sun.xz + vec2(1e-6, 0.0));
  float azimuth = acos(clamp(dot(flatDir, flatSun), -1.0, 1.0)) / PI;
  float dip = horizonDip(altitude);
  float elevation = asin(clamp(dir.y, -1.0, 1.0)) + dip;
  float span = elevation > 0.0 ? PI * 0.5 + dip : PI * 0.5 - dip;
  float v = sign(elevation) * sqrt(abs(elevation) / span);
  return vec2(sqrt(azimuth), v * 0.5 + 0.5);
}

float interleavedNoise(vec2 pixel) {
  return fract(52.9829189 * fract(dot(pixel, vec2(0.06711056, 0.00583715))));
}
