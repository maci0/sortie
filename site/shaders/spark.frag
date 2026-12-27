in float vFade;
in float vDistance;
out vec4 outColor;
uniform sampler2D uCloudDepth;
uniform sampler2D uClouds;
uniform vec2 uSize;
uniform vec3 uTrailSun;
uniform float uSpark;

void main() {
  vec2 q = gl_PointCoord * 2.0 - 1.0;
  float glow = exp(-dot(q, q) * 5.0) - 0.0067;
  vec2 uv = gl_FragCoord.xy / uSize;
  float visible = mix(texture(uClouds, uv).a, 1.0, smoothstep(-0.7, 0.5, texture(uCloudDepth, uv).r - vDistance));
  vec3 color = (uTrailSun * 1.6 + vec3(1.0, 0.72, 0.40) * uSpark) * max(glow, 0.0) * vFade * visible;
  outColor = vec4(color, 0.0);
}
