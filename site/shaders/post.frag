// Bloom from the scene's own mip chain, then exposure, film curve and dither.
in vec2 vUv;
out vec4 outColor;
uniform sampler2D uScene;
uniform vec2 uSize;
uniform float uExposure;
uniform float uSaturation;
uniform float uFrame;
uniform float uSmooth;

vec3 soft(float level) {
  vec2 texel = exp2(level) / uSize;
  vec3 sum = textureLod(uScene, vUv, level).rgb * 4.0;
  sum += (textureLod(uScene, vUv + vec2(texel.x, 0.0), level).rgb + textureLod(uScene, vUv - vec2(texel.x, 0.0), level).rgb +
          textureLod(uScene, vUv + vec2(0.0, texel.y), level).rgb + textureLod(uScene, vUv - vec2(0.0, texel.y), level).rgb) * 2.0;
  sum += textureLod(uScene, vUv + texel, level).rgb + textureLod(uScene, vUv - texel, level).rgb +
         textureLod(uScene, vUv + vec2(texel.x, -texel.y), level).rgb + textureLod(uScene, vUv + vec2(-texel.x, texel.y), level).rgb;
  return sum / 16.0;
}

float tone(vec3 c) {
  float l = dot(c, vec3(0.2126, 0.7152, 0.0722)) * uExposure;
  return l / (1.0 + l);
}

// The craft and trails are drawn without multisampling, so soften only their hard edges.
vec3 scene() {
  vec3 c = texelFetch(uScene, ivec2(gl_FragCoord.xy), 0).rgb;
  if (uSmooth <= 0.0) return c;
  vec2 texel = 0.75 / uSize;
  vec3 n = textureLod(uScene, vUv + vec2(texel.x, texel.y), 0.0).rgb;
  vec3 s = textureLod(uScene, vUv - vec2(texel.x, texel.y), 0.0).rgb;
  vec3 e = textureLod(uScene, vUv + vec2(texel.x, -texel.y), 0.0).rgb;
  vec3 w = textureLod(uScene, vUv + vec2(-texel.x, texel.y), 0.0).rgb;
  vec4 around = vec4(tone(n), tone(s), tone(e), tone(w));
  float low = min(min(around.x, around.y), min(around.z, around.w));
  float high = max(max(around.x, around.y), max(around.z, around.w));
  return mix(c, (n + s + e + w) * 0.25, smoothstep(0.05, 0.16, high - low) * uSmooth);
}

// ACES fit by Stephen Hill.
vec3 film(vec3 c) {
  c = mat3(0.59719, 0.07600, 0.02840, 0.35458, 0.90834, 0.13383, 0.04823, 0.01566, 0.83777) * c;
  c = (c * (c + 0.0245786) - 0.000090537) / (c * (0.983729 * c + 0.4329510) + 0.238081);
  return clamp(mat3(1.60475, -0.10208, -0.00327, -0.53108, 1.10813, -0.07276, -0.07367, -0.00605, 1.07602) * c, 0.0, 1.0);
}

void main() {
  vec3 color = scene();
  vec3 bloom = soft(2.0) * 0.34 + soft(3.0) * 0.28 + soft(4.0) * 0.2 + soft(5.0) * 0.12 + soft(6.0) * 0.06;
  color = mix(color, bloom, 0.13) * uExposure;
  color = film(color);
  float grey = dot(color, vec3(0.2126, 0.7152, 0.0722));
  color = clamp(mix(vec3(grey), color, uSaturation), 0.0, 1.0);
  color = pow(color, vec3(1.0 / 2.2));
  float grain = interleavedNoise(gl_FragCoord.xy + 5.588 * mod(uFrame, 64.0)) - 0.5;
  outColor = vec4(color + grain / 200.0, 1.0);
}
