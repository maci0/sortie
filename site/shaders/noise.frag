// One slice of a tiling 3D texture, drawn once at start-up.
// r: cloud base, g: cell detail for eroding edges, b: broad cover, a: fine wisps.
in vec2 vUv;
out vec4 outColor;
uniform float uSlice;

vec3 hash(ivec3 cell, int period, uint seed) {
  uvec3 v = uvec3((cell % period + period) % period) + seed * 7919u;
  v = v * 1664525u + 1013904223u;
  v.x += v.y * v.z;
  v.y += v.z * v.x;
  v.z += v.x * v.y;
  v ^= v >> 16u;
  v.x += v.y * v.z;
  v.y += v.z * v.x;
  v.z += v.x * v.y;
  return vec3(v & 0xffffu) / 65535.0;
}

float worley(vec3 uvw, int period, uint seed) {
  vec3 p = uvw * float(period);
  ivec3 cell = ivec3(floor(p));
  vec3 f = fract(p);
  float nearest = 1.0;
  for (int z = -1; z <= 1; z++)
    for (int y = -1; y <= 1; y++)
      for (int x = -1; x <= 1; x++) {
        ivec3 o = ivec3(x, y, z);
        vec3 d = vec3(o) + hash(cell + o, period, seed) - f;
        nearest = min(nearest, dot(d, d));
      }
  return 1.0 - sqrt(nearest);
}

float gradient(ivec3 cell, vec3 f, ivec3 o, int period, uint seed) {
  vec3 g = hash(cell + o, period, seed) * 2.0 - 1.0;
  return dot(g, f - vec3(o));
}

float perlin(vec3 uvw, int period, uint seed) {
  vec3 p = uvw * float(period);
  ivec3 c = ivec3(floor(p));
  vec3 f = fract(p);
  vec3 u = f * f * f * (f * (f * 6.0 - 15.0) + 10.0);
  float x00 = mix(gradient(c, f, ivec3(0, 0, 0), period, seed), gradient(c, f, ivec3(1, 0, 0), period, seed), u.x);
  float x10 = mix(gradient(c, f, ivec3(0, 1, 0), period, seed), gradient(c, f, ivec3(1, 1, 0), period, seed), u.x);
  float x01 = mix(gradient(c, f, ivec3(0, 0, 1), period, seed), gradient(c, f, ivec3(1, 0, 1), period, seed), u.x);
  float x11 = mix(gradient(c, f, ivec3(0, 1, 1), period, seed), gradient(c, f, ivec3(1, 1, 1), period, seed), u.x);
  return mix(mix(x00, x10, u.y), mix(x01, x11, u.y), u.z);
}

float perlinFbm(vec3 p, int period, uint seed) {
  float sum = 0.0;
  float amp = 0.5;
  for (int i = 0; i < 4; i++) {
    sum += amp * perlin(p, period << i, seed + uint(i));
    amp *= 0.5;
  }
  return clamp(sum * 1.1 + 0.5, 0.0, 1.0);
}

float worleyFbm(vec3 p, int period, uint seed) {
  return worley(p, period, seed) * 0.625 + worley(p, period * 2, seed + 1u) * 0.25 +
         worley(p, period * 4, seed + 2u) * 0.125;
}

void main() {
  vec3 p = vec3(vUv, uSlice);
  float billow = worleyFbm(p, 4, 11u);
  float base = perlinFbm(p, 4, 3u);
  base = clamp((base - (billow - 1.0)) / (2.0 - billow), 0.0, 1.0);
  outColor = vec4(base, worleyFbm(p, 7, 23u), perlinFbm(p, 3, 41u), worleyFbm(p, 14, 57u));
}
