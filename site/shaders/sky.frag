// Full-resolution backdrop: air, sun, stars and ground, with the cloud deck laid over it.
in vec2 vUv;
out vec4 outColor;
uniform sampler2D uSky;
uniform sampler2D uClouds;
uniform sampler3D uNoise;
uniform vec3 uCamera;
uniform mat3 uBasis;
uniform vec3 uSun;
uniform vec3 uSunColor;
uniform float uTime;
uniform float uStars;
uniform float uGround;

float hash(vec3 p) {
  p = fract(p * vec3(0.1031, 0.1030, 0.0973));
  p += dot(p, p.yxz + 33.33);
  return fract((p.x + p.y) * p.z);
}

vec3 stars(vec3 dir) {
  vec3 sum = vec3(0.0);
  for (int layer = 0; layer < 2; layer++) {
    vec3 q = dir * (layer == 0 ? 130.0 : 260.0);
    vec3 cell = floor(q);
    float seed = hash(cell + float(layer) * 17.0);
    if (seed > 0.982) {
      vec3 centre = cell + 0.5 + 0.3 * vec3(hash(cell + 1.7) - 0.5, hash(cell + 4.1) - 0.5, hash(cell + 9.3) - 0.5);
      float glow = smoothstep(0.34, 0.0, length(q - centre));
      float bright = pow((seed - 0.982) / 0.018, 4.0) * 1.6 + 0.12;
      vec3 tint = mix(vec3(0.75, 0.86, 1.0), vec3(1.0, 0.88, 0.74), hash(cell + 2.9));
      sum += tint * glow * glow * bright;
    }
  }
  return sum;
}

void main() {
  vec2 ndc = vUv * 2.0 - 1.0;
  vec3 dir = normalize(uBasis * vec3(ndc, 1.0));
  float camera = altitudeAt(uCamera);
  vec3 color = texture(uSky, skyUv(dir, uSun, camera)).rgb;

  vec2 land = shell(uCamera, dir, 0.0);
  bool ground = land.x <= land.y && land.x > 0.0;
  if (!ground) {
    float mu = dot(dir, uSun);
    float disc = smoothstep(0.99994, 0.99997, mu);
    color += uSunColor * (disc * 7.0 + pow(max(mu, 0.0), 2600.0) * 0.5);
    if (uStars > 0.0) color += stars(dir) * uStars * smoothstep(-0.02, 0.3, dir.y + horizonDip(camera));
  } else if (uGround > 0.0) {
    vec3 p = uCamera + dir * land.x;
    float field = textureLod(uNoise, vec3(p.xz * 0.11, 0.2), 0.0).r * 0.6 + textureLod(uNoise, vec3(p.xz * 0.9, 0.6), 0.0).g * 0.4;
    vec3 near = vec3(0.012, 0.017, 0.030) * (0.35 + field);
    float haze = 1.0 - exp(-land.x * 0.055);
    vec3 level = normalize(vec3(dir.x, -horizonDip(camera) + 0.004, dir.z));
    vec3 air = textureLod(uSky, skyUv(level, uSun, camera), 0.0).rgb;
    color = mix(color, mix(near * 0.035, air * 0.5, haze), uGround);
  }

  vec4 cloud = texture(uClouds, vUv);
  outColor = vec4(color * cloud.a + cloud.rgb, 1.0);
}
