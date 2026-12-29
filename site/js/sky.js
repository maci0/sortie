// @ts-check
// The sky behind the page: atmosphere, clouds, flights and runway, in plain WebGL2.

/**
 * @typedef {object} Pose
 * @property {number[]} camera  position in km; y is up and the launch site is the origin
 * @property {number} yaw       heading in degrees, 0 looks along -z, positive turns right
 * @property {number} pitch     degrees above the horizontal
 * @property {number[]} tall    yaw and pitch added in a portrait window
 * @property {number} fov       vertical field of view in degrees
 * @property {number} sun       sun elevation in degrees
 * @property {number} sunYaw    sun heading in degrees
 * @property {number} exposure
 * @property {number} saturation
 * @property {number} cover     cloud cover, 0 to 1
 * @property {number} lead      position of the lead craft on its loop, 0 to 1
 * @property {number} leadTrail length of its contrail as a share of the loop
 * @property {number} depart    1 while the lead craft takes off from the runway instead, else 0
 * @property {number} fleet     visibility of the rest of the fleet, 0 to 1
 * @property {number} zoom      how far the camera backs off as the fleet grows, 0 to 1
 * @property {number} trail     contrail opacity
 * @property {number} stars
 * @property {number} lamps     runway light level
 */

/**
 * Chainable uniform setters for the bound program.
 * @typedef {object} Uniforms
 * @property {(key: string, v: number) => Uniforms} f
 * @property {(key: string, v: number) => Uniforms} i
 * @property {(key: string, x: number, y: number) => Uniforms} v2
 * @property {(key: string, v: number[]) => Uniforms} v3
 * @property {(key: string, m: Float32Array) => Uniforms} m3
 * @property {(key: string, m: Float32Array) => Uniforms} m4
 * @property {(key: string, texture: WebGLTexture, target?: number) => Uniforms} tex
 */

const RAD = Math.PI / 180;
const FLEET = 905;
const RIBBON = 72;

/** @type {Record<string, [string, string]>} */
const PROGRAMS = {
  noise: ["quad.vert", "noise.frag"],
  atmosphere: ["quad.vert", "atmosphere.frag"],
  clouds: ["quad.vert", "clouds.frag"],
  sky: ["quad.vert", "sky.frag"],
  trail: ["trail.vert", "trail.frag"],
  craft: ["craft.vert", "craft.frag"],
  spark: ["spark.vert", "spark.frag"],
  lamp: ["lamp.vert", "lamp.frag"],
  post: ["quad.vert", "post.frag"],
};
const FLIGHT_STAGES = new Set(["trail.vert", "craft.vert", "spark.vert"]);

/** @param {string} base */
async function loadSources(base) {
  const names = [...new Set([...Object.values(PROGRAMS).flat(), "common.glsl", "flight.glsl"])];
  const texts = await Promise.all(
    names.map(async (name) => {
      const response = await fetch(new URL(name, base));
      if (!response.ok) throw new Error(`${name}: HTTP ${response.status}`);
      return response.text();
    }),
  );
  return new Map(names.map((name, i) => [name, texts[i]]));
}

/**
 * Sunlight left after crossing the atmosphere to a given altitude.
 * @param {number} altitude km
 * @param {number} elevation radians
 */
function sunlight(altitude, elevation) {
  const R = 6360;
  const r = R + altitude;
  const limb = -Math.sqrt(Math.max(1 - (R / r) ** 2, 0));
  const c = Math.max(Math.sin(elevation), limb + 0.004);
  const reach = -r * c + Math.sqrt(r * r * (c * c - 1) + (R + 100) ** 2);
  const depth = [0, 0, 0];
  let previous = 0;
  for (let i = 1; i <= 40; i++) {
    const t = reach * (i / 40) ** 2;
    const mid = (t + previous) / 2;
    const h = Math.max(Math.sqrt(r * r + mid * mid + 2 * r * mid * c) - R, 0);
    const air = Math.exp(-h / 8);
    const mie = 3.0e-3 * Math.exp(-h / 1.2);
    const ozone = 1.15 * Math.max(0, 1 - Math.abs(h - 25) / 15);
    [5.802, 13.558, 33.1].forEach((k, j) => {
      depth[j] += (k * 1e-3 * air + mie + [0.65, 1.881, 0.085][j] * 1e-3 * ozone) * (t - previous);
    });
    previous = t;
  }
  const up = Math.min(Math.max((Math.sin(elevation) - limb + 0.02) / 0.03, 0), 1);
  return depth.map((d) => Math.exp(-d) * up);
}

/** Runway edge, threshold, centre-line and approach lights, plus scattered towns. */
function lampData() {
  /** @type {number[]} */
  const out = [];
  /** @param {number} x @param {number} z @param {number} size @param {number[]} color */
  const put = (x, z, size, color) => {
    out.push(x, 0.004 - (x * x + z * z) / 12720, z, size, ...color);
  };
  const white = [1.0, 0.86, 0.62];
  const half = 0.035;
  for (let i = 0; i <= 50; i++) {
    const z = -i * 0.06;
    const tone = i > 40 ? [1.0, 0.62, 0.16] : white;
    put(-half, z, 0.011, tone);
    put(half, z, 0.011, tone);
    if (i > 0) put(0, z, 0.007, i > 44 ? [1.0, 0.12, 0.08] : [0.9, 0.95, 1.0]);
  }
  for (let i = -6; i <= 6; i++) {
    put((i * half) / 6, 0.012, 0.010, [0.10, 1.0, 0.42]);
    put((i * half) / 6, -3.03, 0.009, [1.0, 0.10, 0.06]);
  }
  for (let i = 1; i <= 30; i++) {
    const z = 0.03 * i + 0.02;
    for (let j = -1; j <= 1; j++) put(j * 0.0042, z, 0.0042, white);
    if (i === 10) for (let j = -9; j <= 9; j++) put(j * 0.0055, z, 0.0042, white);
  }
  for (let i = 0; i < 4; i++) put(-0.062 - i * 0.009, -0.32, 0.013, i < 2 ? [1.0, 0.95, 0.9] : [1.0, 0.09, 0.05]);
  for (let i = 0; i <= 60; i++) put(0.12, -i * 0.05, 0.006, [0.10, 0.28, 1.0]);
  // A fixed seed keeps the towns in place between visits.
  let seed = 20261212;
  const random = () => {
    seed = (Math.imul(seed, 1664525) + 1013904223) | 0;
    return (((seed >>> 16) ^ seed) & 0xffff) / 65536;
  };
  for (let town = 0; town < 110; town++) {
    const a = random() * Math.PI * 2;
    const d = 1.6 + 22 * random() ** 1.4;
    const cx = Math.cos(a) * d;
    const cz = -3 + Math.sin(a) * d;
    const spread = 0.4 + random() * 1.5;
    const turn = random() * Math.PI;
    const streets = 7 + Math.floor(random() * 10);
    for (let street = 0; street < streets; street++) {
      const across = street % 2;
      const shift = (random() - 0.5) * spread;
      const length = spread * (0.35 + random() * 0.65);
      const warm = random();
      const tone = [0.95, 0.52 + warm * 0.30, 0.18 + warm * 0.45];
      const lamps = Math.floor(length / 0.042);
      for (let i = 0; i < lamps; i++) {
        const t = (i / lamps - 0.5) * length;
        const [u, v] = across ? [t, shift] : [shift, t];
        const x = cx + u * Math.cos(turn) - v * Math.sin(turn);
        const z = cz + u * Math.sin(turn) + v * Math.cos(turn);
        if (Math.abs(x) > 0.3 || z < -3.6 || z > 1.4) put(x, z, 0.004 + random() * 0.004, tone);
      }
    }
  }
  return new Float32Array(out);
}

/** The logo's arrowhead, folded along its spine. Positions then flat normals. */
function dartData() {
  const nose = [0, 0, 1];
  const tail = [0, 0.10, -0.42];
  const keel = [0, -0.24, -0.34];
  const left = [-0.62, 0.17, -0.78];
  const right = [0.62, 0.17, -0.78];
  const faces = [
    [nose, tail, left],
    [nose, right, tail],
    [nose, keel, tail],
    [nose, left, keel],
    [nose, keel, right],
    [keel, left, tail],
    [keel, tail, right],
  ];
  return new Float32Array(
    faces.flatMap(([a, b, c]) => {
      const u = b.map((v, i) => v - a[i]);
      const w = c.map((v, i) => v - a[i]);
      const n = [u[1] * w[2] - u[2] * w[1], u[2] * w[0] - u[0] * w[2], u[0] * w[1] - u[1] * w[0]];
      const l = Math.hypot(...n);
      return [a, b, c].flatMap((v) => [...v, ...n.map((x) => x / l)]);
    }),
  );
}

export class Sky {
  /**
   * @param {HTMLCanvasElement} canvas
   * @param {string} shaderBase
   */
  static async create(canvas, shaderBase) {
    const gl = canvas.getContext("webgl2", { alpha: false, antialias: false, depth: false, powerPreference: "high-performance" });
    if (!gl) throw new Error("WebGL2 is unavailable");
    if (!gl.getExtension("EXT_color_buffer_float") && !gl.getExtension("EXT_color_buffer_half_float")) {
      throw new Error("float render targets are unavailable");
    }
    const sky = new Sky(gl, await loadSources(shaderBase));
    await sky.#compile();
    sky.#prepare();
    return sky;
  }

  /** @type {WebGL2RenderingContext} */ #gl;
  /** @type {Map<string, string>} */ #sources;
  /** @type {Map<string, { program: WebGLProgram, at: Map<string, WebGLUniformLocation | null> }>} */ #programs = new Map();
  /** @type {{ width: number, height: number, cloudWidth: number, cloudHeight: number }} */ #size = { width: 0, height: 0, cloudWidth: 0, cloudHeight: 0 };
  /** @type {Record<string, WebGLTexture>} */ #textures = {};
  /** @type {Record<string, WebGLFramebuffer>} */ #targets = {};
  /** @type {Record<string, WebGLVertexArrayObject>} */ #meshes = {};
  /** @type {WebGLTexture[]} */ #sized = [];
  #lampCount = 0;
  #dartCount = 0;
  #frame = 0;
  #flip = 0;
  /** @type {Float32Array | null} */ #lastView = null;
  #airKey = "";
  cloudScale = 0.5;
  steps = 96;

  /** @param {WebGL2RenderingContext} gl @param {Map<string, string>} sources */
  constructor(gl, sources) {
    this.#gl = gl;
    this.#sources = sources;
  }

  async #compile() {
    const gl = this.#gl;
    const parallel = gl.getExtension("KHR_parallel_shader_compile");
    /** @param {string} name */
    const text = (name) => /** @type {string} */ (this.#sources.get(name));
    const head = `#version 300 es\nprecision highp float;\nprecision highp int;\nprecision highp sampler3D;\n${text("common.glsl")}`;
    const jobs = Object.entries(PROGRAMS).map(([name, stages]) => {
      const program = gl.createProgram();
      stages.forEach((stage, i) => {
        const shader = /** @type {WebGLShader} */ (gl.createShader(i === 0 ? gl.VERTEX_SHADER : gl.FRAGMENT_SHADER));
        gl.shaderSource(shader, head + (FLIGHT_STAGES.has(stage) ? text("flight.glsl") : "") + text(stage));
        gl.compileShader(shader);
        gl.attachShader(program, shader);
      });
      gl.linkProgram(program);
      return { name, program };
    });
    for (const { name, program } of jobs) {
      while (parallel && !gl.getProgramParameter(program, parallel.COMPLETION_STATUS_KHR)) {
        await new Promise((resolve) => setTimeout(resolve, 8));
      }
      if (!gl.getProgramParameter(program, gl.LINK_STATUS)) {
        const logs = (gl.getAttachedShaders(program) ?? []).map((s) => gl.getShaderInfoLog(s)).join("\n");
        throw new Error(`${name}: ${gl.getProgramInfoLog(program)}\n${logs}`);
      }
      this.#programs.set(name, { program, at: new Map() });
    }
  }

  /**
   * Binds a program and returns chainable uniform setters.
   * @param {string} name
   * @returns {Uniforms}
   */
  #use(name) {
    const entry = this.#programs.get(name);
    if (!entry) throw new Error(`no program ${name}`);
    const gl = this.#gl;
    gl.useProgram(entry.program);
    let unit = 0;
    /** @param {string} key */
    const at = (key) => {
      if (!entry.at.has(key)) entry.at.set(key, gl.getUniformLocation(entry.program, key));
      return entry.at.get(key) ?? null;
    };
    /** @type {Uniforms} */
    const set = {
      f: (key, v) => {
        gl.uniform1f(at(key), v);
        return set;
      },
      i: (key, v) => {
        gl.uniform1i(at(key), v);
        return set;
      },
      v2: (key, x, y) => {
        gl.uniform2f(at(key), x, y);
        return set;
      },
      v3: (key, v) => {
        gl.uniform3f(at(key), v[0], v[1], v[2]);
        return set;
      },
      m3: (key, m) => {
        gl.uniformMatrix3fv(at(key), false, m);
        return set;
      },
      m4: (key, m) => {
        gl.uniformMatrix4fv(at(key), false, m);
        return set;
      },
      tex: (key, texture, target = gl.TEXTURE_2D) => {
        gl.activeTexture(gl.TEXTURE0 + unit);
        gl.bindTexture(target, texture);
        gl.uniform1i(at(key), unit++);
        return set;
      },
    };
    return set;
  }

  /** @param {string} name @param {number} width @param {number} height @param {boolean} [mips] */
  #texture(name, width, height, mips = false) {
    const gl = this.#gl;
    const texture = gl.createTexture();
    gl.bindTexture(gl.TEXTURE_2D, texture);
    const levels = mips ? Math.floor(Math.log2(Math.max(width, height))) + 1 : 1;
    gl.texStorage2D(gl.TEXTURE_2D, levels, gl.RGBA16F, width, height);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, mips ? gl.LINEAR_MIPMAP_LINEAR : gl.LINEAR);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
    gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
    this.#textures[name] = texture;
    return texture;
  }

  /** @param {string} name @param {WebGLTexture[]} attachments */
  #target(name, attachments) {
    const gl = this.#gl;
    if (this.#targets[name]) gl.deleteFramebuffer(this.#targets[name]);
    const target = gl.createFramebuffer();
    gl.bindFramebuffer(gl.FRAMEBUFFER, target);
    attachments.forEach((texture, i) => {
      gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0 + i, gl.TEXTURE_2D, texture, 0);
    });
    gl.drawBuffers(attachments.map((_, i) => gl.COLOR_ATTACHMENT0 + i));
    if (gl.checkFramebufferStatus(gl.FRAMEBUFFER) !== gl.FRAMEBUFFER_COMPLETE) throw new Error(`${name}: incomplete framebuffer`);
    this.#targets[name] = target;
  }

  /** @param {string} name @param {Float32Array} data @param {number[]} layout attribute sizes */
  #mesh(name, data, layout) {
    const gl = this.#gl;
    const mesh = gl.createVertexArray();
    gl.bindVertexArray(mesh);
    gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
    gl.bufferData(gl.ARRAY_BUFFER, data, gl.STATIC_DRAW);
    const stride = layout.reduce((a, b) => a + b, 0) * 4;
    let offset = 0;
    layout.forEach((size, i) => {
      gl.enableVertexAttribArray(i);
      gl.vertexAttribPointer(i, size, gl.FLOAT, false, stride, offset);
      offset += size * 4;
    });
    gl.bindVertexArray(null);
    this.#meshes[name] = mesh;
    return data.length / (stride / 4);
  }

  #prepare() {
    const gl = this.#gl;
    this.#meshes.none = gl.createVertexArray();
    const ribbon = new Float32Array((RIBBON + 1) * 4);
    for (let i = 0; i <= RIBBON; i++) ribbon.set([i / RIBBON, -1, i / RIBBON, 1], i * 4);
    this.#mesh("ribbon", ribbon, [2]);
    this.#dartCount = this.#mesh("dart", dartData(), [3, 3]);
    this.#lampCount = this.#mesh("lamps", lampData(), [4, 3]);

    const n = 128;
    const noise = gl.createTexture();
    this.#textures.noise = noise;
    gl.bindTexture(gl.TEXTURE_3D, noise);
    // Eight bits per channel would show as contour lines across the cloud tops.
    gl.texStorage3D(gl.TEXTURE_3D, 8, gl.RGBA16F, n, n, n);
    gl.texParameteri(gl.TEXTURE_3D, gl.TEXTURE_MIN_FILTER, gl.LINEAR_MIPMAP_LINEAR);
    gl.texParameteri(gl.TEXTURE_3D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
    for (const wrap of [gl.TEXTURE_WRAP_S, gl.TEXTURE_WRAP_T, gl.TEXTURE_WRAP_R]) gl.texParameteri(gl.TEXTURE_3D, wrap, gl.REPEAT);
    const target = gl.createFramebuffer();
    gl.bindFramebuffer(gl.FRAMEBUFFER, target);
    gl.viewport(0, 0, n, n);
    gl.bindVertexArray(this.#meshes.none);
    const draw = this.#use("noise");
    for (let z = 0; z < n; z++) {
      gl.framebufferTextureLayer(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, noise, 0, z);
      draw.f("uSlice", (z + 0.5) / n);
      gl.drawArrays(gl.TRIANGLES, 0, 3);
    }
    gl.deleteFramebuffer(target);
    gl.bindTexture(gl.TEXTURE_3D, noise);
    gl.generateMipmap(gl.TEXTURE_3D);

    this.#target("air", [this.#texture("air", 256, 192)]);
  }

  /** @param {number} width @param {number} height device pixels */
  resize(width, height) {
    const gl = this.#gl;
    const cloudWidth = Math.max(2, Math.round(width * this.cloudScale));
    const cloudHeight = Math.max(2, Math.round(height * this.cloudScale));
    const s = this.#size;
    if (s.width === width && s.height === height && s.cloudWidth === cloudWidth) return;
    for (const texture of this.#sized) gl.deleteTexture(texture);
    gl.canvas.width = width;
    gl.canvas.height = height;
    this.#size = { width, height, cloudWidth, cloudHeight };
    const scene = this.#texture("scene", width, height, true);
    this.#target("scene", [scene]);
    this.#sized = [scene];
    for (const i of [0, 1]) {
      const color = this.#texture(`cloud${i}`, cloudWidth, cloudHeight);
      const depth = this.#texture(`depth${i}`, cloudWidth, cloudHeight);
      this.#target(`cloud${i}`, [color, depth]);
      this.#sized.push(color, depth);
    }
    this.#lastView = null;
  }

  /**
   * Milliseconds until the GPU has done everything asked of it so far.
   * @param {number} limit give up after this long
   */
  async drain(limit) {
    const gl = this.#gl;
    const start = performance.now();
    const fence = gl.fenceSync(gl.SYNC_GPU_COMMANDS_COMPLETE, 0);
    gl.flush();
    if (!fence) return Infinity;
    while (gl.clientWaitSync(fence, 0, 0) === gl.TIMEOUT_EXPIRED) {
      if (performance.now() - start > limit) return Infinity;
      await new Promise((resolve) => setTimeout(resolve, 1));
    }
    gl.deleteSync(fence);
    return gl.isContextLost() ? Infinity : performance.now() - start;
  }

  /**
   * @param {Pose} pose
   * @param {number} count flights in the air, 1 to 905
   * @param {number} time seconds
   * @param {boolean} [still] discard temporal history
   */
  render(pose, count, time, still = false) {
    const gl = this.#gl;
    const { width, height, cloudWidth, cloudHeight } = this.#size;
    if (!width) return;
    const aspect = width / height;
    const focal = 1 / Math.tan((pose.fov * RAD) / 2);
    const [sy, cy] = [Math.sin(pose.yaw * RAD), Math.cos(pose.yaw * RAD)];
    const [sp, cp] = [Math.sin(pose.pitch * RAD), Math.cos(pose.pitch * RAD)];
    const forward = [sy * cp, sp, -cy * cp];
    const right = [cy, 0, sy];
    const up = [-sy * sp, cp, cy * sp];
    const basis = new Float32Array([
      ...right.map((v) => (v * aspect) / focal),
      ...up.map((v) => v / focal),
      ...forward,
    ]);
    const c = pose.camera;
    /** @param {number[]} a */
    const dot = (a) => a[0] * c[0] + a[1] * c[1] + a[2] * c[2];
    const [fx, fy] = [focal / aspect, focal];
    // Rows are right, up, a constant depth and distance along the view.
    const view = new Float32Array([
      right[0] * fx, up[0] * fy, 0, forward[0],
      right[1] * fx, up[1] * fy, 0, forward[1],
      right[2] * fx, up[2] * fy, 0, forward[2],
      -dot(right) * fx, -dot(up) * fy, 0, -dot(forward),
    ]);
    const elevation = pose.sun * RAD;
    const sun = [Math.sin(pose.sunYaw * RAD) * Math.cos(elevation), Math.sin(elevation), -Math.cos(pose.sunYaw * RAD) * Math.cos(elevation)];
    const altitude = Math.max(c[1] + (c[0] * c[0] + c[2] * c[2]) / 12720, 0.02);
    const { noise, air } = this.#textures;

    gl.disable(gl.BLEND);
    gl.bindVertexArray(this.#meshes.none);

    const key = `${altitude.toFixed(2)} ${pose.sun.toFixed(2)}`;
    if (key !== this.#airKey) {
      this.#airKey = key;
      gl.bindFramebuffer(gl.FRAMEBUFFER, this.#targets.air);
      gl.viewport(0, 0, 256, 192);
      this.#use("atmosphere").f("uAltitude", altitude).f("uSunElevation", elevation);
      gl.drawArrays(gl.TRIANGLES, 0, 3);
    }

    const cloudSun = sunlight(2, elevation);
    const last = this.#flip;
    this.#flip = 1 - last;
    const now = this.#flip;
    gl.bindFramebuffer(gl.FRAMEBUFFER, this.#targets[`cloud${now}`]);
    gl.viewport(0, 0, cloudWidth, cloudHeight);
    this.#use("clouds")
      .tex("uNoise", noise, gl.TEXTURE_3D)
      .tex("uSky", air)
      .tex("uHistory", this.#textures[`cloud${last}`])
      .tex("uHistoryDepth", this.#textures[`depth${last}`])
      .v3("uCamera", c)
      .m3("uBasis", basis)
      .m4("uPreviousView", this.#lastView ?? view)
      .v3("uSun", sun)
      .v3("uSunColor", cloudSun)
      .v2("uSize", cloudWidth, cloudHeight)
      .f("uFrame", this.#frame % 1024)
      .f("uTime", time)
      .f("uKeep", this.#lastView && !still ? 0.9 : 0)
      .f("uCover", pose.cover)
      .i("uSteps", this.steps);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
    this.#lastView = view;
    const clouds = this.#textures[`cloud${now}`];
    const depth = this.#textures[`depth${now}`];

    gl.bindFramebuffer(gl.FRAMEBUFFER, this.#targets.scene);
    gl.viewport(0, 0, width, height);
    this.#use("sky")
      .tex("uSky", air)
      .tex("uClouds", clouds)
      .tex("uNoise", noise, gl.TEXTURE_3D)
      .v3("uCamera", c)
      .m3("uBasis", basis)
      .v3("uSun", sun)
      .v3("uSunColor", sunlight(altitude, elevation))
      .f("uTime", time)
      .f("uStars", pose.stars)
      .f("uGround", Math.min(pose.lamps, 1));
    gl.drawArrays(gl.TRIANGLES, 0, 3);

    gl.enable(gl.BLEND);
    gl.blendFunc(gl.ONE, gl.ONE_MINUS_SRC_ALPHA);
    const flights = pose.fleet > 0.001 ? Math.min(FLEET, Math.ceil(count)) : 1;
    const high = sunlight(5, elevation);
    const trailSun = high.map((v) => v * 0.34);
    const blue = [0.030, 0.052, 0.088];
    const day = Math.min(Math.max((pose.sun + 7) / 14, 0.02), 1);
    const trailAir = blue.map((v) => v * day * 1.35);
    /** @param {Uniforms} set */
    const flight = (set) =>
      set.m4("uView", view).v3("uCamera", c).v2("uSize", width, height).f("uFocal", focal).f("uTime", time)
        .f("uCount", count).f("uFleet", pose.fleet).f("uLead", pose.lead).f("uDepart", pose.depart).f("uScale", pose.depart ? 0.026 : 0.16)
        .v3("uSun", sun).v3("uTrailSun", trailSun).v3("uTrailAir", trailAir);
    if (pose.trail > 0.001) {
      gl.bindVertexArray(this.#meshes.ribbon);
      flight(this.#use("trail").tex("uCloudDepth", depth).tex("uClouds", clouds).tex("uNoise", noise, gl.TEXTURE_3D))
        .f("uLeadLength", pose.leadTrail)
        .f("uTrailAlpha", pose.trail);
      gl.drawArraysInstanced(gl.TRIANGLE_STRIP, 0, (RIBBON + 1) * 2, flights);
      gl.bindVertexArray(this.#meshes.dart);
      flight(this.#use("craft")).f("uBank", 1);
      gl.enable(gl.CULL_FACE);
      gl.drawArraysInstanced(gl.TRIANGLES, 0, this.#dartCount, flights);
      gl.disable(gl.CULL_FACE);
      gl.bindVertexArray(this.#meshes.none);
      gl.blendFunc(gl.ONE, gl.ONE);
      flight(this.#use("spark").tex("uCloudDepth", depth).tex("uClouds", clouds)).f("uSpark", pose.depart ? 0.08 : 0.55);
      gl.drawArraysInstanced(gl.POINTS, 0, 1, flights);
    }
    if (pose.lamps > 0.001) {
      gl.blendFunc(gl.ONE, gl.ONE);
      gl.bindVertexArray(this.#meshes.lamps);
      this.#use("lamp").m4("uView", view).v2("uSize", width, height).f("uFocal", focal).v3("uCamera", c).f("uLamps", pose.lamps * 0.5);
      gl.drawArrays(gl.POINTS, 0, this.#lampCount);
    }
    gl.disable(gl.BLEND);
    gl.bindVertexArray(this.#meshes.none);

    gl.bindTexture(gl.TEXTURE_2D, this.#textures.scene);
    gl.generateMipmap(gl.TEXTURE_2D);
    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    this.#use("post").tex("uScene", this.#textures.scene).v2("uSize", width, height).f("uExposure", pose.exposure).f("uSaturation", pose.saturation).f("uSmooth", pose.depart ? 0 : pose.trail).f("uFrame", this.#frame);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
    this.#frame++;
  }
}
