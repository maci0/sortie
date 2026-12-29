// A camera-facing ribbon along the flown part of a loop.
layout(location = 0) in vec2 aAlong;
out vec2 vAcross;
out float vAge;
out float vFade;
out float vDistance;
out vec3 vDir;
flat out float vFleet;
uniform float uLeadLength;

void main() {
  float id = float(gl_InstanceID);
  float shown = presence(id);
  float head = headAt(id);
  float len = id < 0.5 ? min(uLeadLength, head) : 0.52;
  float s = head - aAlong.x * len;
  // A trail never crosses the launch point into the previous lap.
  float wrap = id < 0.5 ? 1.0 : smoothstep(0.0, 0.03, s);
  s = max(s, 0.0);

  vec3 p = pathAt(id, s);
  vec3 ahead = pathAt(id, s + 0.002);
  vec4 clip = uView * vec4(p, 1.0);
  vec4 clipAhead = uView * vec4(ahead, 1.0);
  vec2 aspect = vec2(uSize.x / uSize.y, 1.0);
  vec2 along = (clipAhead.xy / clipAhead.w - clip.xy / clip.w) * aspect;
  along = length(along) > 1e-7 ? normalize(along) : vec2(1.0, 0.0);
  vec2 side = vec2(-along.y, along.x) / aspect;

  float age = aAlong.x;
  float width = id < 0.5 ? mix(0.0625, 0.594, pow(age, 0.7)) * uScale : mix(0.012, 0.055, age);
  // Keep far trails at least a pixel wide and dim them instead.
  float floorWidth = (id < 0.5 ? 1.7 : 1.15) / uSize.y * 2.0;
  float drawn = max(width * uFocal / max(clip.w, 0.01), floorWidth);
  float thin = clamp(width * uFocal / max(clip.w, 0.01) / floorWidth, 0.0, 1.0);

  gl_Position = clip.w > 0.02 ? clip + vec4(side * aAlong.y * drawn * clip.w, 0.0, 0.0) : vec4(2.0, 2.0, 2.0, 1.0);
  vAcross = vec2(aAlong.y, s * (id < 0.5 ? 60.0 : 24.0) + id);
  vAge = age;
  vFleet = min(id, 1.0);
  vFade = shown * wrap * mix(thin, 1.0, id < 0.5 ? 0.7 : 0.45);
  vDistance = length(p - uCamera);
  vDir = (p - uCamera) / vDistance;
}
