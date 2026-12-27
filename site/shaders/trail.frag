in vec2 vAcross;
in float vAge;
in float vFade;
in float vDistance;
in vec3 vDir;
flat in float vFleet;
out vec4 outColor;
uniform sampler2D uCloudDepth;
uniform sampler2D uClouds;
uniform sampler3D uNoise;
uniform vec2 uSize;
uniform vec3 uSun;
uniform vec3 uTrailSun;
uniform vec3 uTrailAir;
uniform float uTrailAlpha;

void main() {
  float edge = 1.0 - abs(vAcross.x);
  float puff = texture(uNoise, vec3(vAcross.x * 0.12, vAcross.y * 0.11, 0.4)).g;
  float body = smoothstep(0.0, mix(0.9, 0.55, puff), edge + (puff - 0.62) * vAge * 0.8);
  float alpha = body * vFade * uTrailAlpha * smoothstep(1.0, 0.3, vAge) * mix(1.0, vFleet > 0.5 ? 0.24 : 0.66, smoothstep(0.0, 0.3, vAge));

  vec2 uv = gl_FragCoord.xy / uSize;
  float cloudDistance = texture(uCloudDepth, uv).r;
  float through = texture(uClouds, uv).a;
  alpha *= mix(through, 1.0, smoothstep(-0.7, 0.5, cloudDistance - vDistance));
  if (alpha < 0.002) discard;

  float mu = max(dot(vDir, uSun), 0.0);
  vec3 color = uTrailSun * (0.55 + 1.5 * pow(mu, 6.0)) + uTrailAir;
  outColor = vec4(color * alpha, alpha);
}
