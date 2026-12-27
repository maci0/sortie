// Sky radiance seen from the camera's altitude, for unit sun irradiance.
in vec2 vUv;
out vec4 outColor;
uniform float uAltitude;
uniform float uSunElevation;

const float TOP = 100.0;
const vec3 RAYLEIGH = vec3(5.802, 13.558, 33.1) * 1e-3;
const float MIE = 2.6e-3;
const float MIE_EXTINCTION = 3.0e-3;
const vec3 OZONE = vec3(0.650, 1.881, 0.085) * 1.15e-3;

vec3 opticalDepth(float altitude, float cosine) {
  // Distance to the top of the atmosphere, then a coarse march weighted to low altitudes.
  float r = PLANET + altitude;
  float reach = -r * cosine + sqrt(max(r * r * (cosine * cosine - 1.0) + (PLANET + TOP) * (PLANET + TOP), 0.0));
  vec3 depth = vec3(0.0);
  float previous = 0.0;
  for (int i = 1; i <= 10; i++) {
    float t = reach * pow(float(i) / 10.0, 2.0);
    float mid = 0.5 * (t + previous);
    float h = max(sqrt(r * r + mid * mid + 2.0 * r * mid * cosine) - PLANET, 0.0);
    vec3 sigma = RAYLEIGH * exp(-h / 8.0) + MIE_EXTINCTION * exp(-h / 1.2) + OZONE * max(0.0, 1.0 - abs(h - 25.0) / 15.0);
    depth += sigma * (t - previous);
    previous = t;
  }
  return depth;
}

void main() {
  float dip = horizonDip(uAltitude);
  float c = vUv.y * 2.0 - 1.0;
  float span = c > 0.0 ? PI * 0.5 + dip : PI * 0.5 - dip;
  float elevation = sign(c) * c * c * span - dip;
  float azimuth = vUv.x * vUv.x * PI;

  vec3 dir = vec3(cos(elevation) * sin(azimuth), sin(elevation), cos(elevation) * cos(azimuth));
  vec3 sun = vec3(0.0, sin(uSunElevation), cos(uSunElevation));
  vec3 origin = vec3(0.0, PLANET + uAltitude, 0.0);

  float r = origin.y;
  float discTop = r * r * (dir.y * dir.y - 1.0) + (PLANET + TOP) * (PLANET + TOP);
  float reach = -r * dir.y + sqrt(max(discTop, 0.0));
  float discGround = r * r * (dir.y * dir.y - 1.0) + PLANET * PLANET;
  bool ground = c < 0.0;
  if (ground) reach = min(reach, -r * dir.y - sqrt(max(discGround, 0.0)));

  float mu = dot(dir, sun);
  float phaseR = 3.0 / (16.0 * PI) * (1.0 + mu * mu);
  const float g = 0.78;
  float phaseM = 3.0 / (8.0 * PI) * ((1.0 - g * g) * (1.0 + mu * mu)) / ((2.0 + g * g) * pow(1.0 + g * g - 2.0 * g * mu, 1.5));

  vec3 light = vec3(0.0);
  vec3 through = vec3(1.0);
  float previous = 0.0;
  const int STEPS = 32;
  for (int i = 1; i <= STEPS; i++) {
    float t = reach * pow(float(i) / float(STEPS), 1.8);
    float dt = t - previous;
    vec3 p = origin + dir * (previous + 0.5 * dt);
    previous = t;
    float radius = length(p);
    float h = max(radius - PLANET, 0.0);
    float cosine = dot(p, sun) / radius;
    float limb = -sqrt(max(1.0 - (PLANET / radius) * (PLANET / radius), 0.0));
    vec3 sunlight = exp(-opticalDepth(h, max(cosine, limb + 0.002))) * smoothstep(limb - 0.012, limb + 0.012, cosine);
    vec3 rayleigh = RAYLEIGH * exp(-h / 8.0);
    float mie = exp(-h / 1.2);
    vec3 sigma = rayleigh + MIE_EXTINCTION * mie + OZONE * max(0.0, 1.0 - abs(h - 25.0) / 15.0);
    // The last term stands in for higher scattering orders, softened past the terminator.
    vec3 dusk = vec3(0.16, 0.30, 0.74) * 0.62;
    vec3 soft = mix(dusk, exp(-opticalDepth(h, max(cosine, 0.02)) * 0.5), smoothstep(-0.05, 0.16, cosine)) * smoothstep(-0.19, 0.10, cosine);
    vec3 source = sunlight * (rayleigh * phaseR + MIE * mie * phaseM) + soft * (rayleigh + MIE * mie * 0.4) * 0.040;
    vec3 stepThrough = exp(-sigma * dt);
    light += through * source * (1.0 - stepThrough) / max(sigma, vec3(1e-7));
    through *= stepThrough;
  }
  if (ground) {
    float cosine = max(sun.y, 0.0);
    vec3 albedo = vec3(0.012, 0.028, 0.052);
    light += through * albedo / PI * (exp(-opticalDepth(0.0, max(cosine, 0.01))) * cosine + 0.02 * smoothstep(-0.1, 0.2, sun.y));
  }
  outColor = vec4(light, 1.0);
}
