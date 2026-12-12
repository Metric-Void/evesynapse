// The fitting hologram: the hull in the ring, drawn with WebGL 2 in the
// theme's --holo colours. The server picks everything shown
// (internal/holo): the canvas's data-holo carries each part's mesh and
// where it sits (a T3 is its fitted subsystems), the ship's bounds and
// the rest pose. Until the meshes are drawn, and on browsers without
// WebGL 2 or JavaScript, the server's line still shows in its place.
//
// The look: the nearest surface lit at its rim, the hull's creases as
// lines (those behind it as ghosts), horizontal contour bands, a scan
// that sweeps nose to tail, and a polar projector grid that turns with
// the ship. It assembles bottom to top when it first shows. With
// reduced motion it shows still, at rest. It draws only while visible
// and only while something moves.
//
// fit.js calls FitHolo.refresh(fresh) after each re-simulate: when the
// parts are the same the live canvas moves into the fresh markup as it
// is, turned where it was; when they differ (a subsystem swapped) the
// same context loads the new parts.
/**
 * The canvas's data-holo, from holo.View.Data.
 * @typedef {Object} HoloData
 * @property {{m: string, o: number[]}[]} p parts: mesh URL and where it sits, metres
 * @property {number[]} b bounds of all parts: min x y z, max x y z, metres
 * @property {number[]} r rest pose: yaw and pitch, radians
 */
var FitHolo = (function () {
  "use strict";

  var CREASE_COS = Math.cos(40 * Math.PI / 180);
  var AUTO_TURN = 2 * Math.PI / 90; // radians a second
  var REVEAL_S = 1.2;
  var IDLE_MS = 2500; // after a drag, this long before the idle turn returns
  var MAX_SPIN = 6; // radians a second a release can throw
  var DRIFT = 1.1; // how fast a thrown turn settles, per second
  var FOLLOW = 14; // how fast the view catches the hand, per second
  var PITCH_MIN = -0.35, PITCH_MAX = 1.25;
  var INSPECT_PITCH_MIN = -1.35, INSPECT_PITCH_MAX = 1.35;
  var ZOOM_MIN = 0.55, ZOOM_MAX = 3.8;
  var RING_PITCH = 0.36;
  var reduced = window.matchMedia("(prefers-reduced-motion: reduce)");
  var meshes = new Map(); // URL -> Promise of a decoded mesh
  var holos = new Set();

  // --- ESH2 (the format is described in internal/holo/holo.go) ------

  function decode(buf) {
    var b = new Uint8Array(buf);
    var dv = new DataView(buf);
    var p = 0;
    if (b[0] !== 69 || b[1] !== 83 || b[2] !== 72 || b[3] !== 50) throw new Error("not ESH2");
    p = 4;
    function uv() {
      var v = 0, s = 1, c;
      do { c = b[p++]; v += (c & 127) * s; s *= 128; } while (c & 128);
      return v;
    }
    var nv = uv(), nt = uv();
    var cx = dv.getFloat32(p, true), cy = dv.getFloat32(p + 4, true), cz = dv.getFloat32(p + 8, true), half = dv.getFloat32(p + 12, true);
    p += 16;
    var qmax = (1 << (b[p++] - 1)) - 1;
    var ncodes = uv(), codes = p; p += ncodes;
    var nextra = uv(), xp = p; p += nextra;
    function xuv() {
      var v = 0, s = 1, c;
      do { c = b[xp++]; v += (c & 127) * s; s *= 128; } while (c & 128);
      return v;
    }
    var idx = new Uint32Array(nt * 3);
    var pred = new Int32Array(nv * 3).fill(-1);
    var ea = new Int32Array(16), eb = new Int32Array(16), eo = new Int32Array(16), ehead = 0;
    var vr = new Int32Array(32), vhead = 0;
    var next = 0, ci = codes;
    function pushEdge(a, c, o) { ea[ehead] = a; eb[ehead] = c; eo[ehead] = o; ehead = (ehead + 1) & 15; }
    function pushVert(v) { vr[vhead] = v; vhead = (vhead + 1) & 31; }
    function ref(code, pa, pb, po) {
      if (code === 0) {
        var id = next++;
        pred[id * 3] = pa; pred[id * 3 + 1] = pb; pred[id * 3 + 2] = po;
        pushVert(id);
        return id;
      }
      if (code < 15) return vr[(vhead - code) & 31];
      var u = xuv();
      if (u < 18) return vr[(vhead - 15 - u) & 31];
      var back = next - 1 - (u - 18);
      pushVert(back);
      return back;
    }
    for (var t = 0; t < nt; t++) {
      var code = b[ci++], e = code >> 4, a, c, r;
      if (e < 15) {
        var k = (ehead - 1 - e) & 15;
        a = ea[k]; c = eb[k];
        r = ref(code & 15, a, c, eo[k]);
        pushEdge(r, c, a);
        pushEdge(a, r, c);
      } else {
        a = ref(b[ci++], -1, -1, -1);
        c = ref(b[ci++], -1, -1, -1);
        r = ref(b[ci++], -1, -1, -1);
        pushEdge(c, a, r);
        pushEdge(r, c, a);
        pushEdge(a, r, c);
      }
      idx[t * 3] = a; idx[t * 3 + 1] = c; idx[t * 3 + 2] = r;
    }
    var q = new Int32Array(nv * 3);
    for (var ax = 0; ax < 3; ax++) {
      var lo = p, hi = p + nv;
      for (var i = 0; i < nv; i++) {
        var z = b[lo + i] | (b[hi + i] << 8);
        var d = (z >>> 1) ^ -(z & 1);
        var g = 0;
        if (pred[i * 3] >= 0) g = q[pred[i * 3] * 3 + ax] + q[pred[i * 3 + 1] * 3 + ax] - q[pred[i * 3 + 2] * 3 + ax];
        else if (i > 0) g = q[(i - 1) * 3 + ax];
        q[i * 3 + ax] = g + d;
      }
      p += 2 * nv;
    }
    var pos = new Float32Array(nv * 3), f = half / qmax;
    for (var j = 0; j < nv; j++) {
      pos[j * 3] = cx + q[j * 3] * f;
      pos[j * 3 + 1] = cy + q[j * 3 + 1] * f;
      pos[j * 3 + 2] = cz + q[j * 3 + 2] * f;
    }
    return { pos: pos, idx: idx };
  }

  function loadMesh(url) {
    var m = meshes.get(url);
    if (!m) {
      m = fetch(url).then(function (r) {
        if (!r.ok) throw new Error(url + ": " + r.status);
        return r.arrayBuffer();
      }).then(decode);
      m.catch(function () { meshes.delete(url); });
      meshes.set(url, m);
    }
    return m;
  }

  // --- geometry: the parts placed, crease-aware normals, lines ------

  // buildPart places one part and returns it indexed: a vertex per
  // position and normal (normals smoothed only across shallow edges, so
  // a crease splits its vertices and nothing else does), the triangles
  // over them, and the line segments the hologram draws: creases and
  // open borders, as the stills do.
  function buildPart(o, m) {
    var nv = m.pos.length / 3, n = m.idx.length / 3;
    var pos = new Float32Array(m.pos.length);
    for (var i = 0; i < nv; i++) {
      pos[i * 3] = m.pos[i * 3] + o[0];
      pos[i * 3 + 1] = m.pos[i * 3 + 1] + o[1];
      pos[i * 3 + 2] = m.pos[i * 3 + 2] + o[2];
    }
    // Face normals, area weighted (unnormalised) and unit.
    var fw = new Float32Array(n * 3), fu = new Float32Array(n * 3);
    for (var t = 0; t < n; t++) {
      var a = m.idx[t * 3] * 3, c = m.idx[t * 3 + 1] * 3, d = m.idx[t * 3 + 2] * 3;
      var ux = pos[c] - pos[a], uy = pos[c + 1] - pos[a + 1], uz = pos[c + 2] - pos[a + 2];
      var vx = pos[d] - pos[a], vy = pos[d + 1] - pos[a + 1], vz = pos[d + 2] - pos[a + 2];
      var nx = uy * vz - uz * vy, ny = uz * vx - ux * vz, nz = ux * vy - uy * vx;
      var l = Math.hypot(nx, ny, nz) || 1;
      fw[t * 3] = nx; fw[t * 3 + 1] = ny; fw[t * 3 + 2] = nz;
      fu[t * 3] = nx / l; fu[t * 3 + 1] = ny / l; fu[t * 3 + 2] = nz / l;
    }
    // Faces around each vertex (compressed rows).
    var start = new Uint32Array(nv + 1);
    for (var u = 0; u < n * 3; u++) start[m.idx[u] + 1]++;
    for (var s = 0; s < nv; s++) start[s + 1] += start[s];
    var fill = start.slice(0, nv), around = new Uint32Array(n * 3);
    for (var w = 0; w < n * 3; w++) around[fill[m.idx[w]]++] = (w / 3) | 0;
    // Each corner's normal; corners of one vertex with the same normal
    // share an output vertex (first[v] chains them through next).
    var outPos = new Float32Array(n * 9), outNrm = new Float32Array(n * 9), idx = new Uint32Array(n * 3);
    var first = new Int32Array(nv).fill(-1), chain = new Int32Array(n * 3), count = 0;
    for (var tt = 0; tt < n; tt++) {
      var fx = fu[tt * 3], fy = fu[tt * 3 + 1], fz = fu[tt * 3 + 2];
      for (var k = 0; k < 3; k++) {
        var v = m.idx[tt * 3 + k], sx = 0, sy = 0, sz = 0;
        for (var r = start[v]; r < start[v + 1]; r++) {
          var f = around[r];
          if (fu[f * 3] * fx + fu[f * 3 + 1] * fy + fu[f * 3 + 2] * fz >= CREASE_COS) {
            sx += fw[f * 3]; sy += fw[f * 3 + 1]; sz += fw[f * 3 + 2];
          }
        }
        var ln = Math.hypot(sx, sy, sz) || 1;
        sx /= ln; sy /= ln; sz /= ln;
        var at = first[v];
        while (at >= 0 && (outNrm[at * 3] !== sx || outNrm[at * 3 + 1] !== sy || outNrm[at * 3 + 2] !== sz)) at = chain[at];
        if (at < 0) {
          at = count++;
          outPos[at * 3] = pos[v * 3]; outPos[at * 3 + 1] = pos[v * 3 + 1]; outPos[at * 3 + 2] = pos[v * 3 + 2];
          outNrm[at * 3] = sx; outNrm[at * 3 + 1] = sy; outNrm[at * 3 + 2] = sz;
          chain[at] = first[v];
          first[v] = at;
        }
        idx[tt * 3 + k] = at;
      }
    }
    // Half-edges sorted by their undirected key find shared edges.
    var keys = new Float64Array(n * 3);
    for (var h = 0; h < n * 3; h++) {
      var v0 = m.idx[h], v1 = m.idx[h - (h % 3) + ((h % 3) + 1) % 3];
      keys[h] = v0 < v1 ? v0 * nv + v1 : v1 * nv + v0;
    }
    var order = new Uint32Array(n * 3);
    for (var oi = 0; oi < n * 3; oi++) order[oi] = oi;
    order.sort(function (x, y) { return keys[x] - keys[y]; });
    var lines = [];
    for (var gi = 0; gi < order.length;) {
      var gj = gi + 1;
      while (gj < order.length && keys[order[gj]] === keys[order[gi]]) gj++;
      var draw = gj - gi !== 2;
      if (!draw) {
        var t0 = (order[gi] / 3) | 0, t1 = (order[gi + 1] / 3) | 0;
        draw = fu[t0 * 3] * fu[t1 * 3] + fu[t0 * 3 + 1] * fu[t1 * 3 + 1] + fu[t0 * 3 + 2] * fu[t1 * 3 + 2] < CREASE_COS;
      }
      if (draw) {
        var he = order[gi], e0 = m.idx[he], e1 = m.idx[he - (he % 3) + ((he % 3) + 1) % 3];
        lines.push(pos[e0 * 3], pos[e0 * 3 + 1], pos[e0 * 3 + 2], pos[e1 * 3], pos[e1 * 3 + 1], pos[e1 * 3 + 2]);
      }
      gi = gj;
    }
    return { pos: outPos.subarray(0, count * 3), nrm: outNrm.subarray(0, count * 3), idx: idx, lines: lines };
  }

  // build places the parts one task each, so a T3's four parts never
  // hold up a frame together, and joins them into one indexed mesh.
  function build(parts, decoded) {
    var built = [];
    return decoded.reduce(function (p, m, pi) {
      return p.then(function () {
        built.push(buildPart(parts[pi].o, m));
        return new Promise(function (done) { setTimeout(done, 0); });
      });
    }, Promise.resolve()).then(function () {
      var nv = 0, ni = 0, nl = 0;
      built.forEach(function (b) { nv += b.pos.length; ni += b.idx.length; nl += b.lines.length; });
      var pos = new Float32Array(nv), nrm = new Float32Array(nv), idx = new Uint32Array(ni), lines = new Float32Array(nl);
      var vp = 0, ip = 0, lp = 0;
      built.forEach(function (b) {
        var base = vp / 3;
        pos.set(b.pos, vp); nrm.set(b.nrm, vp);
        for (var i = 0; i < b.idx.length; i++) idx[ip + i] = b.idx[i] + base;
        lines.set(b.lines, lp);
        vp += b.pos.length; ip += b.idx.length; lp += b.lines.length;
      });
      return { pos: pos, normals: nrm, idx: idx, lines: lines };
    });
  }

  // --- shaders ------------------------------------------------------

  var PLACE = [
    "uniform mat3 uRot; uniform vec3 uCenter; uniform vec2 uScaleXY; uniform float uScaleZ; uniform vec2 uOffset;",
    "vec4 place(vec3 p, out vec3 r) { r = uRot * (p - uCenter); return vec4(r.xy * uScaleXY + uOffset, -r.z * uScaleZ, 1.0); }"
  ].join("\n");

  var SURF_VS = "#version 300 es\n" + PLACE + [
    "in vec3 aPos; in vec3 aNrm;",
    "out vec3 vN; out vec3 vP;",
    "void main() { vec3 r; gl_Position = place(aPos, r); vN = uRot * aNrm; vP = aPos; }"
  ].join("\n");

  // Shared by the surface and the lines: the assembly front, the scan
  // and the contour bands, all in model space.
  var COMMON_FS = [
    "uniform vec3 uGlow; uniform vec3 uHi; uniform vec3 uLo;",
    "uniform float uTime; uniform float uReveal; uniform float uScan;",
    "uniform vec3 uMin; uniform vec3 uMax;",
    "float revealEdge(vec3 p) {",
    "  float y = (p.y - uMin.y) / max(uMax.y - uMin.y, 1e-3);",
    "  if (y > uReveal) discard;",
    "  return uReveal >= 1.0 ? 0.0 : smoothstep(0.08, 0.0, uReveal - y);",
    "}",
    "float scanBand(vec3 p) {",
    "  float z = (uMax.z - p.z) / max(uMax.z - uMin.z, 1e-3);",
    "  return uScan < 0.0 ? 0.0 : exp(-pow((z - uScan) / 0.03, 2.0));",
    "}"
  ].join("\n");

  var SURF_FS = "#version 300 es\nprecision highp float;\n" + COMMON_FS + [
    "uniform float uBand;",
    "in vec3 vN; in vec3 vP; out vec4 o;",
    "void main() {",
    "  float edge = revealEdge(vP);",
    "  vec3 n = normalize(vN);",
    "  float fres = pow(1.0 - abs(n.z), 2.2);",
    "  float key = max(dot(gl_FrontFacing ? n : -n, normalize(vec3(-0.45, 0.75, 0.5))), 0.0);",
    "  float x = (vP.y - uMin.y) / uBand;",
    "  float band = 1.0 - smoothstep(0.6, 1.6, min(fract(x), 1.0 - fract(x)) / max(fwidth(x), 1e-4));",
    "  float scan = scanBand(vP);",
    "  vec3 c = uLo * 0.12 + uGlow * (0.05 + 0.8 * fres) + uHi * (0.1 * key + 0.16 * band + 0.55 * scan + 1.4 * edge);",
    "  c *= 0.92 + 0.08 * sin(gl_FragCoord.y * 1.4 - uTime * 2.5);",
    "  o = vec4(c, clamp(max(c.r, max(c.g, c.b)), 0.0, 1.0));",
    "}"
  ].join("\n");

  var LINE_VS = "#version 300 es\n" + PLACE + [
    "in vec3 aPos; out vec3 vP; out float vNear;",
    "void main() { vec3 r; gl_Position = place(aPos, r); vP = aPos; vNear = clamp(0.5 + r.z * uScaleZ * 0.625, 0.0, 1.0); }"
  ].join("\n");

  var LINE_FS = "#version 300 es\nprecision highp float;\n" + COMMON_FS + [
    "uniform vec3 uColor; uniform float uAlpha;",
    "in vec3 vP; in float vNear; out vec4 o;",
    "void main() {",
    "  float edge = revealEdge(vP);",
    "  vec3 c = uColor * uAlpha * (0.3 + 0.7 * vNear) * (1.0 + 2.5 * scanBand(vP)) + uHi * edge;",
    "  o = vec4(c, clamp(max(c.r, max(c.g, c.b)), 0.0, 1.0));",
    "}"
  ].join("\n");

  var GRID_VS = "#version 300 es\n" + PLACE + [
    "in vec2 aXZ; uniform float uFloor; uniform float uRadius; uniform mat3 uGridRot; uniform vec3 uGridShift; out vec2 vL;",
    "void main() { vL = aXZ; vec3 r = uGridRot * vec3(aXZ.x * uRadius, uFloor, aXZ.y * uRadius) + uGridShift; gl_Position = vec4(r.xy * uScaleXY + uOffset, -r.z * uScaleZ, 1.0); }"
  ].join("\n");

  var GRID_FS = "#version 300 es\nprecision highp float;\n" + [
    "uniform vec3 uGlow; uniform vec3 uHi; uniform float uTime; uniform float uAppear;",
    "in vec2 vL; out vec4 o;",
    "float line(float d, float w) { return 1.0 - smoothstep(0.5, 1.5, d / max(w, 1e-5)); }",
    "void main() {",
    "  float r = length(vL);",
    "  if (r > 1.0) discard;",
    "  float w = fwidth(r);",
    "  float rings = line(abs(fract(r * 6.0 + 0.5) - 0.5) / 6.0, w);",
    "  float step = 6.2831853 / 24.0;",
    "  float a = atan(vL.y, vL.x);",
    "  float spoke = line(abs(r * sin(a - round(a / step) * step)), w) * smoothstep(0.12, 0.4, r);",
    "  float rim = exp(-pow((r - 0.985) / 0.01, 2.0));",
    "  float sweep = pow(max(cos(a - uTime * 0.35), 0.0), 24.0) * smoothstep(0.2, 0.9, r);",
    "  float fade = smoothstep(1.0, 0.45, r);",
    "  vec3 c = uGlow * ((0.2 * rings + 0.09 * spoke) * fade + 0.06 * (1.0 - r) + 0.12 * sweep) + uHi * 0.45 * rim;",
    "  c *= uAppear;",
    "  o = vec4(c, clamp(max(c.r, max(c.g, c.b)), 0.0, 1.0));",
    "}"
  ].join("\n");

  function program(gl, vs, fs) {
    function sh(type, src) {
      var s = gl.createShader(type);
      gl.shaderSource(s, src);
      gl.compileShader(s);
      if (!gl.getShaderParameter(s, gl.COMPILE_STATUS) && !gl.isContextLost()) throw new Error(gl.getShaderInfoLog(s));
      return s;
    }
    var p = gl.createProgram();
    gl.attachShader(p, sh(gl.VERTEX_SHADER, vs));
    gl.attachShader(p, sh(gl.FRAGMENT_SHADER, fs));
    gl.linkProgram(p);
    if (!gl.getProgramParameter(p, gl.LINK_STATUS) && !gl.isContextLost()) throw new Error(gl.getProgramInfoLog(p));
    var u = {}, n = gl.getProgramParameter(p, gl.ACTIVE_UNIFORMS);
    for (var i = 0; i < n; i++) {
      var name = gl.getActiveUniform(p, i).name;
      u[name] = gl.getUniformLocation(p, name);
    }
    return { p: p, u: u, pos: gl.getAttribLocation(p, "aPos"), nrm: gl.getAttribLocation(p, "aNrm"), xz: gl.getAttribLocation(p, "aXZ") };
  }

  // --- colours from the theme ---------------------------------------

  // The canvas wears the three tokens as colour properties (style.css),
  // so the browser resolves color-mix() and scheme overrides for us.
  function parseColour(s, fallback) {
    var m = /^color\(srgb\s+([\d.e-]+)\s+([\d.e-]+)\s+([\d.e-]+)/.exec(s);
    if (m) return [+m[1], +m[2], +m[3]];
    m = /^rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)/.exec(s);
    if (m) return [m[1] / 255, m[2] / 255, m[3] / 255];
    return fallback;
  }

  // --- one hologram --------------------------------------------------

  function Holo(canvas, opts) {
    this.canvas = canvas;
    this.opts = opts || {};
    this.inspect = canvas.getAttribute("data-holo-mode") === "inspect";
    this.box = canvas.closest(this.inspect ? "[data-sim-stage]" : ".fit-vship-holo");
    this.button = this.inspect ? this.box : canvas.closest(".fit-vship-info");
    this.data = canvas.getAttribute("data-holo");
    this.cfg = JSON.parse(this.data);
    this.yaw = this.tyaw = this.cfg.r[0];
    this.pitch = this.tpitch = this.cfg.r[1];
    this.pitchMin = this.inspect ? INSPECT_PITCH_MIN : PITCH_MIN;
    this.pitchMax = this.inspect ? INSPECT_PITCH_MAX : PITCH_MAX;
    this.zoom = this.tzoom = 1;
    this.maxR = 1;
    this.spin = 0;
    this.pitchSpin = 0;
    this.raf = 0;
    this.last = 0;
    this.clock = 0;
    this.reveal = reduced.matches ? 1 : 0;
    this.idleUntil = 0;
    this.visible = true;
    this.geom = null;
    this.colours = { glow: [1, 0.42, 0.1], hi: [1, 0.82, 0.48], lo: [0.84, 0.24, 0.08] };
    this.drag = null;
    this.dragged = false;
    this.pointers = new Map();
    this.pinch = null;
    var gl = canvas.getContext("webgl2", { antialias: true, alpha: true, premultipliedAlpha: true, powerPreference: "low-power" });
    if (!gl) throw new Error("no WebGL 2");
    this.gl = gl;
    this.bind();
    this.setup();
    this.load(this.cfg);
  }

  Holo.prototype.setup = function () {
    var gl = this.gl;
    this.surf = program(gl, SURF_VS, SURF_FS);
    this.line = program(gl, LINE_VS, LINE_FS);
    this.grid = program(gl, GRID_VS, GRID_FS);
    this.bufTri = gl.createBuffer();
    this.bufNrm = gl.createBuffer();
    this.bufIdx = gl.createBuffer();
    this.bufLine = gl.createBuffer();
    this.bufGrid = gl.createBuffer();
    gl.bindBuffer(gl.ARRAY_BUFFER, this.bufGrid);
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
    if (this.geom) this.upload(this.geom);
  };

  Holo.prototype.load = function (cfg) {
    var self = this, want = JSON.stringify(cfg);
    this.want = want;
    Promise.all(cfg.p.map(function (p) { return loadMesh(p.m); })).then(function (decoded) {
      return self.want === want && !self.dead ? build(cfg.p, decoded) : null;
    }).then(function (geom) {
      if (!geom || self.want !== want || self.dead) return;
      self.cfg = cfg;
      self.geom = geom;
      self.upload(self.geom);
      self.readColours();
      self.resize();
      if (!reduced.matches) self.reveal = 0;
      self.wake();
      // Fade the canvas in over the still once a frame is up.
      requestAnimationFrame(function () {
        if (self.dead) return;
        if (self.box) self.box.classList.add("holo-live");
        if (self.opts.onReady) self.opts.onReady();
      });
    }).catch(function (err) {
      if (!self.dead && self.opts.onError) self.opts.onError(err);
    });
  };

  Holo.prototype.upload = function (g) {
    var gl = this.gl;
    gl.bindBuffer(gl.ARRAY_BUFFER, this.bufTri);
    gl.bufferData(gl.ARRAY_BUFFER, g.pos, gl.STATIC_DRAW);
    gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER, this.bufIdx);
    gl.bufferData(gl.ELEMENT_ARRAY_BUFFER, g.idx, gl.STATIC_DRAW);
    gl.bindBuffer(gl.ARRAY_BUFFER, this.bufNrm);
    gl.bufferData(gl.ARRAY_BUFFER, g.normals, gl.STATIC_DRAW);
    gl.bindBuffer(gl.ARRAY_BUFFER, this.bufLine);
    gl.bufferData(gl.ARRAY_BUFFER, g.lines, gl.STATIC_DRAW);
    this.nIdx = g.idx.length;
    this.nLine = g.lines.length / 3;
    var b = this.cfg.b;
    var cx = (b[0] + b[3]) / 2, cy = (b[1] + b[4]) / 2, cz = (b[2] + b[5]) / 2;
    var r2 = 0, pos = g.pos;
    for (var i = 0; i < pos.length; i += 3) {
      var dx = pos[i] - cx, dy = pos[i + 1] - cy, dz = pos[i + 2] - cz;
      var d2 = dx * dx + dy * dy + dz * dz;
      if (d2 > r2) r2 = d2;
    }
    this.maxR = Math.sqrt(r2) || (Math.hypot(b[3] - b[0], b[4] - b[1], b[5] - b[2]) * 0.5) || 1;
  };

  Holo.prototype.readColours = function () {
    var cs = getComputedStyle(this.canvas), c = this.colours;
    c.glow = parseColour(cs.color, c.glow);
    c.hi = parseColour(cs.borderTopColor, c.hi);
    c.lo = parseColour(cs.outlineColor, c.lo);
    this.kick();
  };

  Holo.prototype.bind = function () {
    var self = this, canvas = this.canvas, btn = this.button;
    this.onLost = function (e) { e.preventDefault(); self.stop(); if (self.box) self.box.classList.remove("holo-live"); };
    this.onRestored = function () { self.setup(); self.kick(); if (self.box && self.geom) self.box.classList.add("holo-live"); };
    canvas.addEventListener("webglcontextlost", this.onLost);
    canvas.addEventListener("webglcontextrestored", this.onRestored);
    this.resizer = new ResizeObserver(function () { self.resize(); });
    this.resizer.observe(canvas);
    this.seen = new IntersectionObserver(function (es) {
      self.visible = es[es.length - 1].isIntersecting;
      if (self.visible) self.kick();
      else self.stop();
    });
    this.seen.observe(canvas);
    if (btn) this.bindButton(btn);
  };

  // A drag on the hull turns it; a click without one still opens the
  // ship's details (fit.js), so the click after a drag is swallowed.
  Holo.prototype.setZoom = function (z) {
    if (!this.inspect) return;
    var next = Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, z));
    this.tzoom = next;
    if (reduced.matches) this.zoom = next;
    if (this.opts.onZoom) this.opts.onZoom(next);
    this.idleUntil = performance.now() + IDLE_MS;
    this.wake();
  };

  Holo.prototype.zoomBy = function (factor) {
    this.setZoom(this.tzoom * factor);
  };

  Holo.prototype.resetView = function () {
    this.tyaw = this.cfg.r[0];
    this.tpitch = this.cfg.r[1];
    this.spin = 0;
    this.pitchSpin = 0;
    if (reduced.matches) {
      this.yaw = this.tyaw;
      this.pitch = this.tpitch;
    }
    this.setZoom(1);
  };

  Holo.prototype.bindButton = function (btn) {
    var self = this;
    this.btn = btn;
    function pinchDist() {
      var pts = Array.from(self.pointers.values());
      return Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y);
    }
    this.onDown = function (e) {
      if (!self.geom) return;
      if (self.inspect) {
        if (e.target && e.target.closest && e.target.closest("button, a, input, .ib-sim-ctrls")) return;
        if (e.pointerType !== "touch" && e.button !== 0) return;
        self.pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
        if (e.pointerType === "touch") {
          try { btn.setPointerCapture(e.pointerId); } catch (_) { /* ignore */ }
        }
        if (self.pointers.size >= 2) {
          self.drag = null;
          self.dragged = true;
          if (self.box) self.box.classList.remove("holo-turning");
          self.pinch = { dist: Math.max(pinchDist(), 1), zoom: self.tzoom };
          return;
        }
      } else {
        if (e.isPrimary === false || (e.pointerType !== "touch" && e.button !== 0)) return;
        if (e.pointerType === "touch") {
          try { btn.setPointerCapture(e.pointerId); } catch (_) { /* ignore */ }
        }
      }
      self.drag = { x: e.clientX, y: e.clientY, yaw: self.tyaw, pitch: self.tpitch, id: e.pointerId, t: e.timeStamp, vy: 0, vp: 0 };
      self.dragged = false;
    };
    this.onTouchMove = function (e) {
      if (self.drag || self.pinch || self.inspect) e.preventDefault();
    };
    this.onMove = function (e) {
      if (self.inspect && self.pointers.has(e.pointerId)) {
        self.pointers.set(e.pointerId, { x: e.clientX, y: e.clientY });
        if (self.pinch && self.pointers.size >= 2) {
          if (e.pointerType === "touch") e.preventDefault();
          var dist = pinchDist();
          if (dist > 0) self.setZoom(self.pinch.zoom * (dist / self.pinch.dist));
          return;
        }
      }
      var d = self.drag;
      if (!d || e.pointerId !== d.id) return;
      if (e.pointerType === "touch") e.preventDefault();
      var dx = e.clientX - d.x, dy = e.clientY - d.y;
      if (!self.dragged && Math.hypot(dx, dy) < 5) return;
      if (!self.dragged) {
        self.dragged = true;
        try { btn.setPointerCapture(d.id); } catch (_) { /* already captured */ }
        if (self.box) self.box.classList.add("holo-turning");
      }
      var w = btn.clientWidth || 200;
      var yaw = d.yaw + dx / w * Math.PI;
      var pitch = Math.max(self.pitchMin, Math.min(self.pitchMax, d.pitch + dy / w * 1.6));
      // The turn's speed, smoothed over the last few moves, is what a
      // release throws.
      var step = Math.max(e.timeStamp - d.t, 1) / 1000;
      d.vy = d.vy * 0.5 + (yaw - self.tyaw) / step * 0.5;
      d.vp = d.vp * 0.5 + (pitch - self.tpitch) / step * 0.5;
      d.t = e.timeStamp;
      self.tyaw = yaw;
      self.tpitch = pitch;
      if (reduced.matches) { self.yaw = yaw; self.pitch = pitch; }
      self.spin = 0;
      self.pitchSpin = 0;
      self.idleUntil = performance.now() + IDLE_MS;
      self.wake();
    };
    this.onUp = function (e) {
      if (self.inspect) {
        self.pointers.delete(e.pointerId);
        if (self.pinch) {
          if (self.pointers.size < 2) self.pinch = null;
          if (self.pointers.size === 1) {
            var rem = self.pointers.entries().next().value;
            self.drag = { x: rem[1].x, y: rem[1].y, yaw: self.tyaw, pitch: self.tpitch, id: rem[0], t: e.timeStamp, vy: 0, vp: 0 };
          }
          return;
        }
      }
      var d = self.drag;
      if (!d || e.pointerId !== d.id) return;
      self.drag = null;
      if (self.box) self.box.classList.remove("holo-turning");
      // A pointer held still before letting go throws nothing.
      if (self.dragged && !reduced.matches && e.timeStamp - d.t < 80) {
        self.spin = Math.max(-MAX_SPIN, Math.min(MAX_SPIN, d.vy));
        self.pitchSpin = Math.max(-MAX_SPIN, Math.min(MAX_SPIN, d.vp));
      }
      self.idleUntil = performance.now() + IDLE_MS;
      self.wake();
    };
    this.onWheel = function (e) {
      if (!self.inspect || !self.geom) return;
      e.preventDefault();
      var dy = e.deltaY;
      if (e.deltaMode === 1) dy *= 24;
      else if (e.deltaMode === 2) dy *= 320;
      var rate = e.ctrlKey ? 0.008 : 0.0022;
      self.zoomBy(Math.exp(-dy * rate));
    };
    this.onClick = function (e) {
      if (!self.dragged) return;
      self.dragged = false;
      e.preventDefault();
      e.stopPropagation();
    };
    btn.addEventListener("pointerdown", this.onDown);
    btn.addEventListener("pointermove", this.onMove);
    btn.addEventListener("pointerup", this.onUp);
    btn.addEventListener("pointercancel", this.onUp);
    btn.addEventListener("touchmove", this.onTouchMove, { passive: false });
    if (this.inspect) btn.addEventListener("wheel", this.onWheel, { passive: false });
    btn.addEventListener("click", this.onClick, true);
  };

  Holo.prototype.unbindButton = function () {
    var btn = this.btn;
    if (!btn) return;
    btn.removeEventListener("pointerdown", this.onDown);
    btn.removeEventListener("pointermove", this.onMove);
    btn.removeEventListener("pointerup", this.onUp);
    btn.removeEventListener("pointercancel", this.onUp);
    btn.removeEventListener("touchmove", this.onTouchMove);
    if (this.onWheel) btn.removeEventListener("wheel", this.onWheel);
    btn.removeEventListener("click", this.onClick, true);
    this.pointers.clear();
    this.pinch = null;
    this.btn = null;
  };

  Holo.prototype.resize = function () {
    var dpr = Math.min(window.devicePixelRatio || 1, 2);
    var w, h;
    if (this.inspect) {
      w = Math.min(2048, Math.max(1, Math.round(this.canvas.clientWidth * dpr)));
      h = Math.min(2048, Math.max(1, Math.round(this.canvas.clientHeight * dpr)));
    } else {
      var side = Math.min(2048, Math.max(1, Math.round(Math.min(this.canvas.clientWidth, this.canvas.clientHeight) * dpr)));
      w = side;
      h = side;
    }
    if (this.canvas.width !== w || this.canvas.height !== h) {
      this.canvas.width = w;
      this.canvas.height = h;
    }
    this.kick();
  };

  // animating says whether frames keep coming: continuously while
  // visible; with reduced motion only a drag or zoom moves it.
  Holo.prototype.animating = function () {
    return !reduced.matches;
  };

  // wake restarts the loop after a change, drag, or zoom.
  Holo.prototype.wake = function () {
    this.kick();
  };

  Holo.prototype.kick = function () {
    var self = this;
    if (this.raf || this.dead || !this.geom || !this.visible || document.hidden) return;
    this.raf = requestAnimationFrame(function (t) { self.frame(t); });
  };

  Holo.prototype.stop = function () {
    if (this.raf) cancelAnimationFrame(this.raf);
    this.raf = 0;
    this.last = 0;
  };

  Holo.prototype.frame = function (now) {
    this.raf = 0;
    var dt = this.last ? Math.min((now - this.last) / 1000, 0.1) : 0;
    this.last = now;
    var moving = this.animating(now);
    if (moving) {
      this.clock += dt;
      if (this.reveal < 1) this.reveal = Math.min(1, this.reveal + dt / REVEAL_S);
      if (!this.drag) {
        // Let go, the hull keeps the turn it was given and slows into
        // the slow idle turn (none while it assembles or just after).
        var idle = this.reveal >= 1 && now > this.idleUntil ? AUTO_TURN : 0;
        this.spin += (idle - this.spin) * (1 - Math.exp(-dt * DRIFT));
        this.pitchSpin *= Math.exp(-dt * DRIFT * 2);
        this.tyaw += this.spin * dt;
        this.tpitch += this.pitchSpin * dt;
        if (this.tpitch < this.pitchMin || this.tpitch > this.pitchMax) {
          this.tpitch = Math.max(this.pitchMin, Math.min(this.pitchMax, this.tpitch));
          this.pitchSpin = 0;
        }
      }
      // The view eases after where the hand puts it.
      var k = 1 - Math.exp(-dt * FOLLOW);
      this.yaw += (this.tyaw - this.yaw) * k;
      this.pitch += (this.tpitch - this.pitch) * k;
      this.zoom += (this.tzoom - this.zoom) * k;
    }
    this.draw();
    if (moving) this.kick();
    else this.last = 0;
  };

  Holo.prototype.draw = function () {
    var gl = this.gl, g = this.geom, c = this.colours, b = this.cfg.b;
    if (!g || gl.isContextLost()) return;
    var cx = (b[0] + b[3]) / 2, cy = (b[1] + b[4]) / 2, cz = (b[2] + b[5]) / 2;
    var diag = Math.hypot(b[3] - b[0], b[4] - b[1], b[5] - b[2]) || 1;
    var sy = Math.sin(this.yaw), cyw = Math.cos(this.yaw), sp = Math.sin(this.pitch), cp = Math.cos(this.pitch);
    // Rows: x' = (cy, 0, sy); y' = (sp sy, cp, -sp cy); z' = (-cp sy, sp, cp cy).
    // GL takes columns. The same turn as holo.Rotate.
    var rot = new Float32Array([cyw, sp * sy, -cp * sy, 0, cp, sp, sy, -sp * cyw, cp * cyw]);
    var scaleX, scaleY, scaleZ, offX = 0, offY = 0;
    var gridRot, gridFloor, gridRadius, gridShiftX = 0, gridShiftY = 0, gridShiftZ = 0;
    if (this.inspect) {
      var maxR = Math.max(this.maxR, 1e-3);
      var baseScale = 0.58 / maxR;
      var aspect = this.canvas.width / Math.max(this.canvas.height, 1);
      if (aspect >= 1) {
        scaleX = (baseScale * this.zoom) / aspect;
        scaleY = baseScale * this.zoom;
      } else {
        scaleX = baseScale * this.zoom;
        scaleY = (baseScale * this.zoom) * aspect;
      }
      // Keep clip Z scale independent of zoom so zooming in never clips depth.
      scaleZ = 0.45 / maxR;
      offY = 0.18 / Math.max(this.zoom, 1);
      // Stationary tilted projector ring strictly below the ship's bounding
      // sphere (1.18 * cos(0.36) = 1.104 > 1.0), so the hull never intersects it.
      var cpG = Math.cos(RING_PITCH), spG = Math.sin(RING_PITCH);
      gridRot = new Float32Array([1, 0, 0, 0, cpG, spG, 0, -spG, cpG]);
      gridFloor = 0;
      gridRadius = maxR * 1.12;
      gridShiftY = -maxR * 1.18;
    } else {
      var scale = 2 / diag;
      scaleX = scale;
      scaleY = scale;
      scaleZ = scale * 0.8;
      gridRot = rot;
      gridFloor = b[1] - diag * 0.04 - cy;
      gridRadius = diag * 0.5 * 0.97;
    }
    // The assembly sweeps the time on, the scan runs every eight seconds.
    var scan = -1;
    if (!reduced.matches && this.reveal >= 1) {
      var t = (this.clock - REVEAL_S) % 8;
      if (t < 2.4) scan = t / 2.4 * 1.1 - 0.05;
    }

    gl.viewport(0, 0, this.canvas.width, this.canvas.height);
    gl.clearColor(0, 0, 0, 0);
    gl.clearDepth(1);
    gl.clear(gl.COLOR_BUFFER_BIT | gl.DEPTH_BUFFER_BIT);
    gl.enable(gl.DEPTH_TEST);

    var self = this;
    function common(pr) {
      gl.useProgram(pr.p);
      var u = pr.u;
      if (u.uRot) gl.uniformMatrix3fv(u.uRot, false, rot);
      if (u.uCenter) gl.uniform3f(u.uCenter, cx, cy, cz);
      if (u.uScaleXY) gl.uniform2f(u.uScaleXY, scaleX, scaleY);
      if (u.uScaleZ) gl.uniform1f(u.uScaleZ, scaleZ);
      if (u.uOffset) gl.uniform2f(u.uOffset, offX, offY);
      if (u.uGlow) gl.uniform3fv(u.uGlow, c.glow);
      if (u.uHi) gl.uniform3fv(u.uHi, c.hi);
      if (u.uLo) gl.uniform3fv(u.uLo, c.lo);
      if (u.uTime) gl.uniform1f(u.uTime, self.clock);
      if (u.uReveal) gl.uniform1f(u.uReveal, self.reveal);
      if (u.uScan) gl.uniform1f(u.uScan, scan);
      if (u.uMin) gl.uniform3f(u.uMin, b[0], b[1], b[2]);
      if (u.uMax) gl.uniform3f(u.uMax, b[3], b[4], b[5]);
    }
    function attrib(loc, buf, size) {
      gl.bindBuffer(gl.ARRAY_BUFFER, buf);
      gl.enableVertexAttribArray(loc);
      gl.vertexAttribPointer(loc, size, gl.FLOAT, false, 0, 0);
    }

    // 1. The hull's depth alone, pushed back a hair so its lines win.
    common(this.surf);
    attrib(this.surf.pos, this.bufTri, 3);
    attrib(this.surf.nrm, this.bufNrm, 3);
    gl.uniform1f(this.surf.u.uBand, Math.max(b[4] - b[1], 1) / 22);
    gl.colorMask(false, false, false, false);
    gl.depthMask(true);
    gl.depthFunc(gl.LESS);
    gl.enable(gl.POLYGON_OFFSET_FILL);
    gl.polygonOffset(1, 1);
    gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER, this.bufIdx);
    gl.drawElements(gl.TRIANGLES, this.nIdx, gl.UNSIGNED_INT, 0);
    gl.disable(gl.POLYGON_OFFSET_FILL);

    // Light adds up, as a projection's does.
    gl.colorMask(true, true, true, true);
    gl.depthMask(false);
    gl.enable(gl.BLEND);
    gl.blendFunc(gl.ONE, gl.ONE);

    // 2. The projector grid under the hull, hidden where the hull is.
    common(this.grid);
    gl.uniformMatrix3fv(this.grid.u.uGridRot, false, gridRot);
    gl.uniform3f(this.grid.u.uGridShift, gridShiftX, gridShiftY, gridShiftZ);
    gl.uniform1f(this.grid.u.uFloor, gridFloor);
    gl.uniform1f(this.grid.u.uRadius, gridRadius);
    gl.uniform1f(this.grid.u.uAppear, Math.min(1, this.reveal * 2));
    attrib(this.grid.xz, this.bufGrid, 2);
    gl.disableVertexAttribArray(this.surf.nrm);
    gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);

    // 3. The nearest surface, lit at its rim.
    common(this.surf);
    attrib(this.surf.pos, this.bufTri, 3);
    attrib(this.surf.nrm, this.bufNrm, 3);
    gl.depthFunc(gl.LEQUAL);
    gl.bindBuffer(gl.ELEMENT_ARRAY_BUFFER, this.bufIdx);
    gl.drawElements(gl.TRIANGLES, this.nIdx, gl.UNSIGNED_INT, 0);
    gl.disableVertexAttribArray(this.surf.nrm);

    // 4. Creases in front, then 5. the ones behind as ghosts.
    common(this.line);
    attrib(this.line.pos, this.bufLine, 3);
    gl.uniform3fv(this.line.u.uColor, c.hi);
    gl.uniform1f(this.line.u.uAlpha, 0.85);
    gl.drawArrays(gl.LINES, 0, this.nLine);
    gl.depthFunc(gl.GREATER);
    gl.uniform3fv(this.line.u.uColor, c.glow);
    gl.uniform1f(this.line.u.uAlpha, 0.13);
    gl.drawArrays(gl.LINES, 0, this.nLine);

    gl.disable(gl.BLEND);
    gl.depthMask(true);
    gl.depthFunc(gl.LESS);
  };

  Holo.prototype.destroy = function () {
    this.dead = true;
    this.stop();
    this.unbindButton();
    if (this.resizer) this.resizer.disconnect();
    if (this.seen) this.seen.disconnect();
    this.canvas.removeEventListener("webglcontextlost", this.onLost);
    this.canvas.removeEventListener("webglcontextrestored", this.onRestored);
    var lose = this.gl.getExtension("WEBGL_lose_context");
    if (lose) lose.loseContext();
    holos.delete(this);
  };

  // adopt moves this live hologram into fresh markup from a
  // re-simulate: its canvas takes the fresh one's place.
  Holo.prototype.adopt = function (fresh) {
    var data = fresh.getAttribute("data-holo");
    fresh.replaceWith(this.canvas);
    this.unbindButton();
    this.box = this.canvas.closest(".fit-vship-holo");
    this.button = this.canvas.closest(".fit-vship-info");
    if (this.button) this.bindButton(this.button);
    // Live before anything reads layout: a style pass without the
    // class would fade the rest-pose still back in for a moment.
    if (this.geom && this.box) this.box.classList.add("holo-live");
    this.resize();
    if (data !== this.data) {
      this.data = data;
      this.canvas.setAttribute("data-holo", data);
      // A changed config (a subsystem swapped) keeps the turn and
      // assembles the new parts.
      this.load(JSON.parse(data));
      return;
    }
    this.kick();
  };

  // --- wiring ---------------------------------------------------------

  function start(canvas) {
    if (canvas.fitHolo || !window.WebGL2RenderingContext) return;
    try {
      var h = new Holo(canvas);
      canvas.fitHolo = h;
      holos.add(h);
    } catch (e) { /* no WebGL 2: the still stays */ }
  }

  function init(root) {
    (root || document).querySelectorAll("canvas.fit-holo[data-holo]").forEach(start);
  }

  // refresh is fit.js's call after it swaps in a fresh workbench.
  function refresh(fresh) {
    var canvas = fresh && fresh.querySelector("canvas.fit-holo[data-holo]");
    var live = null;
    holos.forEach(function (h) { if (!h.canvas.isConnected) live = live || h; });
    if (canvas && live) { live.adopt(canvas); return; }
    if (live) live.destroy();
    if (canvas) start(canvas);
  }

  function themeChanged() { holos.forEach(function (h) { h.readColours(); }); }

  if (!window.fitHoloBound) {
    window.fitHoloBound = true;
    document.addEventListener("evesynapse:content-will-swap", function () {
      holos.forEach(function (h) { h.destroy(); });
    });
    document.addEventListener("visibilitychange", function () {
      holos.forEach(function (h) { if (document.hidden) h.stop(); else h.kick(); });
    });
    var onMotion = function () {
      holos.forEach(function (h) { if (reduced.matches) h.reveal = 1; h.kick(); });
    };
    if (reduced.addEventListener) reduced.addEventListener("change", onMotion);
    new MutationObserver(themeChanged).observe(document.documentElement, { attributes: true });
  }

  if (window.EveSynapseContent && window.EveSynapseContent.onReady) {
    window.EveSynapseContent.onReady(init);
  } else if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { init(document); });
  } else {
    init(document);
  }

  function mount(canvas, opts) {
    if (!canvas || !window.WebGL2RenderingContext) return null;
    if (canvas.fitHolo) {
      var data = canvas.getAttribute("data-holo");
      canvas = unmount(canvas) || canvas;
      if (data) canvas.setAttribute("data-holo", data);
    }
    try {
      var h = new Holo(canvas, opts);
      canvas.fitHolo = h;
      holos.add(h);
      return h;
    } catch (e) {
      if (opts && opts.onError) opts.onError(e);
      return null;
    }
  }

  function unmount(canvas) {
    if (!canvas) return null;
    var h = canvas.fitHolo;
    if (h) {
      h.destroy();
      canvas.fitHolo = null;
    }
    var box = canvas.closest("[data-sim-stage]");
    if (box) {
      box.classList.remove("holo-live", "holo-turning");
    }
    canvas.removeAttribute("data-holo");
    // destroy() loses the WebGL context to free GPU memory, which leaves
    // that canvas element permanently lost. Swap in a fresh clone so
    // reopening the modal gets a live WebGL 2 context.
    if (canvas.parentNode) {
      var fresh = canvas.cloneNode(false);
      fresh.removeAttribute("width");
      fresh.removeAttribute("height");
      fresh.removeAttribute("data-holo");
      canvas.replaceWith(fresh);
      return fresh;
    }
    return canvas;
  }

  return { refresh: refresh, mount: mount, unmount: unmount };
})();
