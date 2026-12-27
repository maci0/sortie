// The arrowhead from the logo as a small folded dart, plus a point of light for distance.
layout(location = 0) in vec3 aPosition;
layout(location = 1) in vec3 aNormal;
out vec3 vNormal;
out vec3 vDir;
out float vFade;
uniform float uScale;
uniform float uBank;

void main() {
  float id = float(gl_InstanceID);
  float s = headAt(id);
  vec3 p = pathAt(id, s);
  vec3 forward = normalize(pathAt(id, s + 0.004) - p);
  vec3 next = normalize(pathAt(id, s + 0.024) - pathAt(id, s + 0.020));
  vec3 turn = next - forward;
  vec3 up = normalize(vec3(0.0, 1.0, 0.0) + turn * 9.0 * uBank);
  vec3 right = normalize(cross(forward, up));
  up = cross(right, forward);
  mat3 pose = mat3(right, up, forward);
  float size = uScale * (id < 0.5 ? mix(1.9, 0.6, uFleet) : 0.6) * step(0.001, presence(id));
  vec3 world = p + pose * aPosition * size;
  gl_Position = uView * vec4(world, 1.0);
  vNormal = pose * aNormal;
  vDir = normalize(world - uCamera);
  vFade = presence(id);
}
