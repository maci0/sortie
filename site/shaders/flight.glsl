// Every flight is one closed loop: out, around and back to where it left.
uniform float uTime;
uniform float uCount;
uniform float uFleet;
uniform float uLead;
uniform float uDepart;
uniform float uScale;
uniform vec3 uCamera;
uniform mat4 uView;
uniform vec2 uSize;
uniform float uFocal;

const float GOLDEN = 2.39996323;
const float CAPACITY = 905.0;
const float LAUNCH_ALTITUDE = 1.7;
const float LEAD_ANGLE = -0.35;
const vec3 LEAD_SCALE = vec3(9.0, 9.0, 7.4);

// Control points in (outward, sideways, up), shared by all flights.
const vec3 LOOP[9] = vec3[9](
  vec3(0.00, 0.00, 0.00), vec3(0.30, 0.09, 0.03), vec3(0.74, 0.16, 0.26),
  vec3(1.04, 0.12, 0.74), vec3(1.06, -0.03, 1.08), vec3(0.82, -0.15, 1.04),
  vec3(0.52, -0.17, 0.68), vec3(0.24, -0.11, 0.30), vec3(0.06, -0.03, 0.08));

float rand(float n) {
  return fract(sin(n * 91.3458) * 47453.5453);
}

vec3 loopAt(float s) {
  float x = fract(s) * 9.0;
  int i = int(x);
  float f = x - float(i);
  vec3 a = LOOP[(i + 8) % 9];
  vec3 b = LOOP[i % 9];
  vec3 c = LOOP[(i + 1) % 9];
  vec3 d = LOOP[(i + 2) % 9];
  float f2 = f * f;
  float f3 = f2 * f;
  return (a * (1.0 - 3.0 * f + 3.0 * f2 - f3) + b * (4.0 - 6.0 * f2 + 3.0 * f3) +
          c * (1.0 + 3.0 * f + 3.0 * f2 - 3.0 * f3) + d * f3) / 6.0;
}

// Down the runway, off the ground after 1.6 km and away to the right.
vec3 departAt(float s) {
  float along = 0.05 + 34.0 * pow(max(s, 0.0), 3.2);
  float past = along - 1.6;
  float height = 0.012 + 0.27 * (sqrt(past * past + 0.04) + past);
  float turn = 0.24 * along * along / (along * along + 81.0);
  return vec3(turn * along, height, -along);
}

// Flight 0 is the lead, posed by the page. The rest fill a sunflower disc.
vec3 pathAt(float id, float s) {
  if (id < 0.5 && uDepart > 0.5) return departAt(s);
  vec3 q = loopAt(s);
  float angle;
  vec3 scale;
  if (id < 0.5) {
    angle = LEAD_ANGLE;
    // Once the others join, the lead flies a loop the size of theirs.
    scale = mix(LEAD_SCALE, vec3(2.4, 2.4, 2.4), uFleet);
  } else {
    float rho = sqrt(id / CAPACITY);
    angle = id * GOLDEN;
    float reach = mix(1.6, 17.0, rho);
    scale = vec3(reach, reach * mix(0.9, 0.5, rho), 1.0 + 3.2 * sqrt(rho) - 1.2 * rho * rho + rand(id) * 0.8);
  }
  float c = cos(angle);
  float n = sin(angle);
  return vec3(c * q.x * scale.x - n * q.y * scale.y, LAUNCH_ALTITUDE + q.z * scale.z, n * q.x * scale.x + c * q.y * scale.y);
}

// Where a flight's nose is, 0 to 1 around the loop.
float headAt(float id) {
  if (id < 0.5) return uLead;
  return fract(rand(id + 7.0) + uTime * mix(0.020, 0.032, rand(id + 3.0)));
}

// Fades flights in and out as the count changes, so the count shown is the count drawn.
float presence(float id) {
  if (id < 0.5) return 1.0;
  return clamp(uCount - id, 0.0, 1.0) * uFleet;
}
