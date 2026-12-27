in vec3 vColor;
out vec4 outColor;

void main() {
  vec2 q = gl_PointCoord * 2.0 - 1.0;
  float r = dot(q, q);
  float glow = exp(-r * 14.0) + 0.16 * exp(-r * 3.5) - 0.0055;
  outColor = vec4(vColor * max(glow, 0.0), 0.0);
}
