in vec3 vNormal;
in vec3 vDir;
in float vFade;
out vec4 outColor;
uniform vec3 uSun;
uniform vec3 uTrailSun;
uniform vec3 uTrailAir;

void main() {
  vec3 n = normalize(vNormal);
  if (dot(n, vDir) > 0.0) n = -n;
  float lit = max(dot(n, uSun), 0.0);
  float rim = pow(1.0 - max(dot(n, -vDir), 0.0), 3.0);
  float glint = pow(max(dot(reflect(vDir, n), uSun), 0.0), 40.0);
  // White paint: sun, a bright sky all round, and light bounced up from the cloud tops.
  float bounce = 0.5 - 0.5 * n.y;
  vec3 color = uTrailSun * (lit * 1.5 + bounce * 0.42 + rim * 0.7 + glint * 3.0) + uTrailAir * (1.25 + 0.5 * n.y);
  outColor = vec4(color * vFade, vFade);
}
