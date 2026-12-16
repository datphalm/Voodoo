// Imported only after Voodoo applies the mod. Use the page's own Three.js instance.
import * as THREE from "/build/three.module.js";

export const count = 60000;

// Sample the actual triangles in world space, including animated skinning.
// Keep some samples on small triangles, so the aerials and cables stay legible.
function sampleCity(model, random) {
  const triangles = [];
  let total = 0;
  const sizes = [], a = new THREE.Vector3(), b = new THREE.Vector3();
  model.traverseVisible(mesh => {
    if (!mesh.isMesh) return;
    const {index, attributes} = mesh.geometry;
    const vertices = Array.from({length: attributes.position.count}, (_, i) =>
      mesh.getVertexPosition(i, new THREE.Vector3()).applyMatrix4(mesh.matrixWorld));
    const size = index ? index.count : vertices.length;
    const at = i => vertices[index ? index.getX(i) : i];
    for (let i = 0; i + 2 < size; i += 3) {
      const p = at(i), q = at(i + 1), r = at(i + 2);
      const area = a.subVectors(q, p).cross(b.subVectors(r, p)).length();
      if (!(area > 0)) continue;
      total += area;
      triangles.push(p, q, r);
      sizes.push(total);
    }
  });
  if (!sizes.length || !Number.isFinite(total)) throw Error("No model surfaces");
  const positions = new Float32Array(count * 3);
  let k = 0;
  for (let i = 0; i < count; i++) {
    const distance = total * (i + random()) / count;
    while (k < sizes.length - 1 && sizes[k] < distance) k++;
    const j = (i % 6 ? k : Math.floor(random() * sizes.length)) * 3;
    const u = Math.sqrt(random()), v = random();
    a.copy(triangles[j]).multiplyScalar(1 - u)
      .addScaledVector(triangles[j + 1], u * (1 - v))
      .addScaledVector(triangles[j + 2], u * v).toArray(positions, i * 3);
  }
  return positions;
}

export function plot(attr, pixels) {
  for (let i = 0; i < count; i++) {
    const pixel = pixels[i % pixels.length];
    // Golden and silver ratios spread the samples across each lit cell.
    const dx = ((i * .618034) % 1 - .5) * .86;
    const dy = ((i * .414214) % 1 - .5) * .86;
    attr.setXYZ(i, (pixel % 7 - 3 + dx) * .215,
      (3 - Math.floor(pixel / 7) + dy) * .215, ((i * .73205) % 1 - .5) * .14);
  }
  attr.needsUpdate = true;
}

// Draw the outline of the project mark once to distribute the destination
// coordinates. Each point keeps its own depth, trajectory and color.
function wordShape() {
  const mask = document.createElement("canvas");
  mask.width = 1320;
  mask.height = 416;
  const ctx = mask.getContext("2d");
  ctx.scale(4, 4);
  ctx.fillStyle = "#fff";
  ctx.fill(new Path2D("M22 36H33L47 69.5 61 36H72L52 80H42Z"));
  for (const x of [92, 140, 189, 238, 286]) {
    ctx.beginPath();
    ctx.ellipse(x, 58, 21, 22.5, 0, 0, 2 * Math.PI);
    ctx.ellipse(x, 58, 11.5, 14.2, 0, 0, 2 * Math.PI);
    ctx.fill("evenodd");
  }
  ctx.fillRect(200, 16, 10, 64);
  ctx.globalCompositeOperation = "destination-out";
  ctx.fill(new Path2D("M73 16L80 21 26 92 19 87Z"));
  ctx.globalCompositeOperation = "source-over";
  ctx.fillStyle = "#f40";
  ctx.fill(new Path2D("M74 17L77 19 24 90 21 88Z"));
  for (const [x, y, r] of [[75,18,4],[92,58,4],[140,58,4]]) {
    ctx.beginPath();
    ctx.arc(x, y, r, 0, Math.PI * 2);
    ctx.fill();
  }
  const {data} = ctx.getImageData(0, 0, mask.width, mask.height);
  const pixels = [];
  for (let i = 0; i < data.length; i += 4) {
    if (data[i + 3] > 128) pixels.push(i / 4);
  }
  if (!pixels.length) throw Error("No logo samples");
  return random => {
    const i = pixels[Math.floor(random() * pixels.length)];
    return [(i % mask.width + random() - 660) / 600,
      (208 - Math.floor(i / mask.width) - random()) / 600,
      (random() - .5) * .048, data[4 * i + 1] < 120 ? 1 : 0];
  };
}

export function makeCloud(model) {
  let s = 1997;
  const random = () => ((s = (Math.imul(1664525, s) + 1013904223) >>> 0) / 4294967296);
  const city = sampleCity(model, random);
  const glyph = wordShape();
  const logo = new Float32Array(count * 4), heart = new Float32Array(count * 3);
  const seed = new Float32Array(count * 3);
  for (let i = 0; i < count; i++) {
    // A subtly rippled, hollow heart, with more samples near its silhouette.
    const t = random() * Math.PI * 2;
    const r = Math.sqrt(1 - random() ** 2);
    const thickness = Math.sqrt(1 - r * r) * (random() < .5 ? -1 : 1);
    const radius = .91 + .09 * random();
    const x = r * Math.cos(t), y = r * Math.sin(t);
    heart.set([x * radius, .87 * y * radius + .78 * Math.sqrt(Math.abs(x)) - .326,
      .48 * thickness * radius], 3 * i);
    logo.set(glyph(random), 4 * i);
    seed.set([random(), random(), random()], 3 * i);
  }
  const geometry = new THREE.BufferGeometry();
  for (const [name, data, size] of [["position",city,3],["heart",heart,3],["logo",logo,4],["seed",seed,3]]) {
    geometry.setAttribute(name, new THREE.BufferAttribute(data, size));
  }
  geometry.setAttribute("gridA", new THREE.BufferAttribute(new Float32Array(count * 3), 3));
  geometry.setAttribute("gridB", new THREE.BufferAttribute(new Float32Array(count * 3), 3));
  const material = new THREE.ShaderMaterial({
    blending: THREE.AdditiveBlending, transparent: true, depthWrite: false,
    uniforms: {
      seconds: {value: 0}, height: {value: 0}, progress: {value: 1},
      start: {value: new THREE.Vector4(0, 0, 0, 0)}, finish: {value: new THREE.Vector4(0, 0, 0, 0)}
    },
    vertexShader: `
      uniform float seconds, height, progress;
      uniform vec4 start, finish;
      attribute vec3 gridA, gridB;
      attribute vec3 heart, seed;
      attribute vec4 logo;
      varying vec3 tint;
      varying float energy;
      mat2 spin(float a) { return mat2(cos(a),sin(a),-sin(a),cos(a)); }
      void main() {
        float t = seconds, s = seed.x;
        float f = smoothstep(0., .66, progress - .34*s);
        vec4 weights = mix(start, finish, f);
        float pulse = pow(max(0.,cos(t * 7.54)),12.) + .42*pow(max(0.,cos(t * 7.54 - 1.7)),14.);
        vec3 h = heart * (.735 + .071*pulse);
        h.xz = spin(.48*sin(t*1.55)) * h.xz;
        float fit = min(1., projectionMatrix[1][1]/projectionMatrix[0][0]);
        vec3 word = logo.xyz * .96;
        word.xz = spin(.2*sin(t*1.6)) * word.xz;
        vec3 city = (modelViewMatrix * vec4(position,1.)).xyz;
        float unit = 9. / projectionMatrix[1][1];
        float grid = weights.z + weights.w;
        vec3 shape = weights.z * gridA + weights.w * gridB;
        shape.xz = spin(.15*sin(t*2.)) * shape.xz;
        vec3 goal = (weights.x * h + weights.y * word + shape) * (unit * fit);
        vec3 p = mix(city, vec3(0.,0.,-9.), weights.x + weights.y + grid) + goal;
        float burst = 4.*f*(1.-f)*min(1.,length(start-finish));
        if (max(start.z,start.w) == 1. && max(finish.z,finish.w) == 1.) burst *= .13;
        float angle = seed.z*6.283185 + 3.5*f;
        vec3 drift = vec3(cos(angle),sin(angle),seed.y-.5);
        p += drift * unit * (burst * (.05 + .62*seed.y) + .003*sin(3.*t + 33.*s));
        float rim = smoothstep(.15, .95, abs(heart.x) + .38*abs(heart.y));
        vec3 pink = mix(vec3(1.,.032,.115),vec3(1.,.28,.53), seed.y + .14*rim);
        vec3 paper = mix(vec3(.53,.85,1.),vec3(1.,.075,.002),logo.w);
        vec3 blue = mix(vec3(.19,.43,1.),vec3(.25,1.,.88), smoothstep(-1.6,3.2,position.y));
        if (seed.z < .055) blue = vec3(1.,.43,.07);
        vec3 amber = mix(vec3(1.,.16,.01),vec3(1.,.78,.15),seed.x);
        tint = blue*(1.-weights.x-weights.y-grid) + pink*weights.x + paper*weights.y + amber*grid;
        energy = (.58+.38*s+.19*sin(5.*t+seed.z*90.))*(1. + .66*pulse*weights.x + .65*weights.y);
        float scale = (1.21+.04*weights.x-.45*weights.y-.46*grid)*(1.+.34*burst);
        gl_Position = projectionMatrix * vec4(p,1.);
        gl_PointSize = max(1., height*.007 * scale * (6.8+3.*s) / max(2.,-p.z));
      }`,
    fragmentShader: `
      varying vec3 tint;
      varying float energy;
      void main() {
        vec2 q = gl_PointCoord*2.-1.;
        float r2 = dot(q,q);
        gl_FragColor = vec4(tint, energy * (.78*exp(-16.*r2)+.155*exp(-5.*r2)));
      }`
  });
  const points = new THREE.Points(geometry, material);
  points.frustumCulled = false;
  return points;
}
