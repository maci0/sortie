// Runway and town lights.
layout(location = 0) in vec4 aLamp;
layout(location = 1) in vec3 aColor;
out vec3 vColor;
uniform mat4 uView;
uniform vec2 uSize;
uniform vec3 uCamera;
uniform float uLamps;
uniform float uFocal;

void main() {
  vec4 clip = uView * vec4(aLamp.xyz, 1.0);
  float distance = length(aLamp.xyz - uCamera);
  float size = aLamp.w * uFocal / max(clip.w, 0.001) * uSize.y * 0.5;
  float drawn = clamp(size, 2.4 * uSize.y / 1080.0, 90.0);
  gl_Position = clip.w > 0.004 ? clip : vec4(2.0, 2.0, 2.0, 1.0);
  gl_PointSize = drawn;
  float dim = clamp(size * size / (drawn * drawn), 0.10, 1.0);
  vColor = aColor * dim * uLamps * exp(-distance * 0.03);
}
