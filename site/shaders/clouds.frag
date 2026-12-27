// Ray-marched cloud deck. rgb is in-scattered light, a is transmittance; the second target
// holds the mean cloud distance, which places contrails in front of or behind the deck.
in vec2 vUv;
layout(location = 0) out vec4 outColor;
layout(location = 1) out vec4 outDepth;

uniform sampler3D uNoise;
uniform sampler2D uSky;
uniform sampler2D uHistory;
uniform sampler2D uHistoryDepth;
uniform vec3 uCamera;
uniform mat3 uBasis;
uniform mat4 uPreviousView;
uniform vec3 uSun;
uniform vec3 uSunColor;
uniform vec2 uSize;
uniform float uFrame;
uniform float uTime;
uniform float uKeep;
uniform float uCover;
uniform int uSteps;

const float BASE = 0.9;
const float CEILING = 3.1;
const float FAR = 520.0;
const float SIGMA = 22.0;

float cloudHeight(vec3 p) {
  return (altitudeAt(p) - BASE) / (CEILING - BASE);
}

float density(vec3 p, float lod, bool fine) {
  float h = cloudHeight(p);
  if (h <= 0.0 || h >= 1.0) return 0.0;
  vec3 w = p + vec3(uTime * 0.012, 0.0, uTime * 0.004);
  float broad = textureLod(uNoise, vec3(w.xz * 0.0083, 0.37), 0.0).b;
  float mid = textureLod(uNoise, vec3(w.zx * 0.037 + 0.21, 0.71), 0.0).b;
  float field = broad * 0.5 + mid * 0.5;
  float cover = clamp(uCover + (field - 0.5) * 2.1, 0.0, 1.0);
  // A broken sheet with towers where cover is high.
  float top = mix(0.16, 1.0, smoothstep(0.45, 1.0, cover));
  float profile = smoothstep(0.0, 0.08, h) * (1.0 - smoothstep(top * 0.30, top, h));
  float shape = textureLod(uNoise, w * vec3(0.17, 0.21, 0.17), lod).r;
  float d = shape * profile - (1.0 - cover);
  if (d <= 0.0) return 0.0;
  d /= max(cover, 0.05);
  if (fine) {
    vec4 detail = textureLod(uNoise, w * vec3(0.55, 0.62, 0.55) + shape * 0.1, lod);
    float wisps = textureLod(uNoise, w * 1.9, lod).g;
    float erosion = mix(1.0 - detail.g, detail.g, clamp(h * 3.0, 0.0, 1.0)) * 0.40 + (1.0 - detail.a) * 0.26 + (1.0 - wisps) * 0.26;
    d = clamp((d - erosion * (1.0 - d) * 0.92) * 2.3, 0.0, 1.0);
  }
  return d * mix(0.5, 1.0, h);
}

float phase(float mu, float g) {
  return (1.0 - g * g) / (4.0 * PI * pow(1.0 + g * g - 2.0 * g * mu, 1.5));
}

float sunDepth(vec3 p, float lod) {
  float depth = 0.0;
  float reach = 0.045;
  float t = reach * 0.5;
  for (int i = 0; i < 5; i++) {
    depth += density(p + uSun * t, lod + float(i) * 0.5, i < 3) * reach;
    t += reach * 1.4;
    reach *= 1.9;
  }
  return depth * SIGMA;
}

void main() {
  vec2 ndc = vUv * 2.0 - 1.0;
  vec3 dir = normalize(uBasis * vec3(ndc, 1.0));
  float camera = altitudeAt(uCamera);

  float enter = 0.0;
  float leave = -1.0;
  vec2 top = shell(uCamera, dir, CEILING);
  vec2 bottom = shell(uCamera, dir, BASE);
  if (camera > CEILING) {
    if (top.x <= top.y && top.x > 0.0) {
      enter = top.x;
      leave = bottom.x <= bottom.y && bottom.x > 0.0 ? bottom.x : top.y;
    }
  } else if (camera > BASE) {
    leave = bottom.x <= bottom.y && bottom.x > 0.0 ? bottom.x : top.y;
  } else {
    vec2 land = shell(uCamera, dir, 0.0);
    if (!(land.x <= land.y && land.x > 0.0)) {
      enter = bottom.y;
      leave = top.y;
    }
  }
  leave = min(leave, FAR);

  vec3 light = vec3(0.0);
  float through = 1.0;
  float weighted = 0.0;
  float weight = 0.0;

  if (leave > enter) {
    float mu = dot(dir, uSun);
    float jitter = fract(interleavedNoise(gl_FragCoord.xy) + uFrame * 0.61803399);
    vec3 zenith = textureLod(uSky, skyUv(vec3(0.0, 1.0, 0.0), uSun, camera), 0.0).rgb;
    vec3 around = textureLod(uSky, skyUv(normalize(vec3(-uSun.x, 0.12, -uSun.z)), uSun, camera), 0.0).rgb;
    vec3 toward = textureLod(uSky, skyUv(normalize(vec3(uSun.x, 0.10, uSun.z)), uSun, camera), 0.0).rgb;
    vec3 ambient = (zenith * 0.72 + around * 0.26 + toward * 0.02) * 6.0;

    // Fewer steps have to be longer, or the march ends before it reaches the cloud.
    float stride = max(96.0 / float(uSteps), 1.0);
    float cap = max((leave - enter) / 36.0, 0.02);
    float t = enter;
    float dt = min(max(0.03, enter * 0.009), cap) * stride;
    t += dt * jitter;
    for (int i = 0; i < uSteps; i++) {
      if (t > leave || through < 0.012) break;
      vec3 p = uCamera + dir * t;
      float lod = clamp(log2(max(t * 0.028, 1.0)), 0.0, 4.0);
      float d = density(p, lod, true);
      if (d > 0.002) {
        float depth = sunDepth(p, lod);
        float h = cloudHeight(p);
        // Three softened octaves approximate multiple scattering.
        float lit = 0.0;
        float a = 1.0;
        float b = 1.0;
        float g = 1.0;
        for (int o = 0; o < 3; o++) {
          lit += a * exp(-depth * b) * (phase(mu, 0.80 * g) * 0.42 + phase(mu, -0.22 * g) * 0.58);
          a *= 0.56;
          b *= 0.30;
          g *= 0.55;
        }
        float powder = 1.0 - 0.55 * exp(-d * 9.0);
        vec3 source = uSunColor * lit * 2.9 * powder + ambient * (0.22 + 0.78 * h) * (0.35 + 0.65 * exp(-depth * 0.10)) / (4.0 * PI) * 3.4;
        float sigma = d * SIGMA;
        float stepThrough = exp(-sigma * dt);
        light += through * source * (1.0 - stepThrough);
        weighted += t * through * (1.0 - stepThrough);
        weight += through * (1.0 - stepThrough);
        through *= stepThrough;
        dt = min(max(0.03, t * 0.009), cap) * stride;
      } else {
        dt = min(max(0.05, t * 0.02), cap * 1.6) * stride;
      }
      t += dt;
    }
  }

  float distance = weight > 0.001 ? weighted / weight : FAR;
  if (weight > 0.001) {
    // Haze: far cloud takes on the colour of the air in front of it.
    vec3 level = normalize(vec3(dir.x, max(dir.y, -horizonDip(camera) - 0.02), dir.z));
    vec3 air = textureLod(uSky, skyUv(level, uSun, camera), 0.0).rgb;
    float thickness = mix(0.0135, 0.0045, smoothstep(3.0, 26.0, camera));
    float haze = 1.0 - exp(-max(distance - 2.0, 0.0) * thickness);
    light = mix(light, air * (1.0 - through), haze);
  }

  vec4 color = vec4(light, through);

  // Reproject last frame at the mean cloud distance and keep most of it.
  vec3 anchor = uCamera + dir * min(distance, 120.0);
  vec4 clip = uPreviousView * vec4(anchor, 1.0);
  vec2 past = clip.xy / clip.w * 0.5 + 0.5;
  if (uKeep > 0.0 && clip.w > 0.0 && all(greaterThan(past, vec2(0.0))) && all(lessThan(past, vec2(1.0)))) {
    vec4 history = texture(uHistory, past);
    float pastDistance = texture(uHistoryDepth, past).r;
    float keep = uKeep * (1.0 - smoothstep(0.15, 0.6, abs(pastDistance - distance) / (distance + 1.0)) * 0.35);
    color = mix(color, history, keep);
    distance = mix(distance, pastDistance, keep);
  }
  outColor = color;
  outDepth = vec4(distance, 0.0, 0.0, 1.0);
}
