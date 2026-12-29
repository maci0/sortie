// A light at each nose. At fleet distance this is all that is left of a craft.
out float vFade;
out float vDistance;

void main() {
  float id = float(gl_InstanceID);
  float s = headAt(id);
  vec3 p = pathAt(id, s);
  // The lead is close enough to see, so its light sits behind the tail.
  if (id < 0.5) p -= normalize(pathAt(id, s + 0.004) - p) * 1.25 * uScale * (1.0 - uFleet);
  vec4 clip = uView * vec4(p, 1.0);
  gl_Position = clip.w > 0.02 ? clip : vec4(2.0, 2.0, 2.0, 1.0);
  vDistance = length(p - uCamera);
  vFade = presence(id);
  gl_PointSize = (id < 0.5 ? mix(7.0, 6.5, uFleet) : 6.5) * sqrt(uSize.x * uSize.y) / 1386.0 * (vFade > 0.0 ? 1.0 : 0.0);
}
