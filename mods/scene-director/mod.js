// The stock Three.js r187 keyframes example imports this same local module.
// Use its scene and camera. The page owns the renderer and the animation loop.
if (location.protocol !== "http:" || location.hostname !== "127.0.0.1" ||
    location.pathname !== "/examples/webgl_animation_keyframes.html") {
  throw Error("Serve the Three.js keyframes example locally on 127.0.0.1");
}
const THREE = await import(new URL("/build/three.module.js", location.origin).href);
if (THREE.REVISION !== "187") throw Error("Scene Director needs Three.js r187");
const canvas = document.querySelector("#container > canvas");
if (!canvas) throw Error("Wait for the example's canvas");
const status = voodoo.mount(document.createElement("output"));
status.hidden = true;
status.dataset.voodooMod = "scene-director";
status.dataset.mode = "waiting";
// The launcher serves this locked module alongside the unchanged example.
const {makeCloud, plot, count} = await import(new URL("/voodoo/particles.js", location.origin).href);
const reduced = window.matchMedia("(prefers-reduced-motion: reduce)");
const names = ["home", "wire", "dust", "heart", "voodoo"];

function drawing(text) {
  if (typeof text !== "string" || text.length !== 54 || !/^draw:[.#]{49}$/.test(text)) return null;
  const pixels = [];
  for (let i = 0; i < 49; i++) {
    if (text[i + 5] === "#") pixels.push(i);
  }
  return pixels.length ? pixels : null;
}

const dark = new THREE.Color(0x050812);
const wire = new THREE.MeshBasicMaterial({wireframe:true, color:0x168aff, transparent:true,
  opacity:.058, blending:THREE.AdditiveBlending, depthWrite:false});
let scene, sky, model, original, cloud;
voodoo.style(`
  body:has([data-voodoo-mod="scene-director"]:not([data-mode="home"],[data-mode="waiting"],[data-mode="error"])) #info {
    color: #d7def5;
  }
`);
let requested = "home", mode = "home", since = 0;
function restore() {
  if (!scene || !original) return;
  if (scene.background === dark) scene.background = original.background;
  if (scene.overrideMaterial === wire) scene.overrideMaterial = original.material;
  model.visible = original.model;
  sky.visible = original.sky;
  original = null;
  if (cloud) {
    cloud.removeFromParent();
    cloud.geometry.dispose();
    cloud.material.dispose();
    cloud = null;
    delete status.dataset.points;
  }
}

function change(name, now) {
  const pixels = drawing(name);
  if (name === "home" && (!cloud || mode === "wire")) {
    restore();
  } else {
    original ??= {model:model.visible, sky:sky.visible, material:scene.overrideMaterial, background:scene.background};
    if (name !== "wire" && !cloud) {
      cloud = makeCloud(model);
      scene.add(cloud);
      status.dataset.points = String(count);
    }
    scene.background = dark;
    sky.visible = false;
    scene.overrideMaterial = name === "wire" ? wire : original.material;
    model.visible = name === "wire";
    if (cloud) {
      cloud.visible = !model.visible;
      const u = cloud.material.uniforms;
      u.start.value.lerp(u.finish.value, THREE.MathUtils.smoothstep(u.progress.value, 0, 1));
      const first = pixels && u.start.value.z <= u.start.value.w;
      if (pixels) plot(cloud.geometry.attributes[first ? "gridA" : "gridB"], pixels);
      u.finish.value.set(name === "heart" ? 1 : 0, name === "voodoo" ? 1 : 0,
        first ? 1 : 0, pixels && !first ? 1 : 0);
      u.progress.value = 0;
    }
  }
  mode = name;
  status.dataset.mode = pixels ? "draw" : name;
  status.dataset.revision = String(Number(status.dataset.revision || 0) + 1);
  since = now;
}

function cue(name) {
  if (names.includes(name) || drawing(name)) requested = name;
}
voodoo.onCleanup(voodoo.bus.on("scene.command", cue));
voodoo.onCleanup(() => { restore(); wire.dispose(); });
voodoo.listen(window, "keydown", event => {
  if (event.defaultPrevented || event.shiftKey || event.repeat || event.altKey || event.ctrlKey || event.metaKey ||
      event.isComposing || event.target?.isContentEditable || event.target?.closest?.("input,textarea,select")) return;
  if (/^[0-4]$/.test(event.key)) cue(names[Number(event.key)]);
});
voodoo.patch(THREE.Scene.prototype, "onBeforeRender", next => function(renderer, target, camera, buffer) {
  const result = next.apply(this, arguments);
  if (buffer || renderer.domElement !== canvas || !camera.isPerspectiveCamera || voodoo.signal.aborted) return result;
  if (!scene) {
    model = this.children.find(object => object.isGroup);
    sky = this.children.find(object => object.isSky);
    if (!model || !sky) return result;
    scene = this;
    status.dataset.mode = mode;
  }
  if (scene !== this) return result;
  const now = performance.now() / 1000;
  try {
    if (requested !== mode) change(requested, now);
    if (cloud && cloud.visible) {
      const u = cloud.material.uniforms;
      u.seconds.value = reduced.matches ? 0.32 : now - since;
      u.height.value = canvas.height;
      const updating = u.start.value.z + u.start.value.w > .99 && status.dataset.mode === "draw";
      u.progress.value = reduced.matches ? 1 : Math.min(1, (now - since) / (updating ? .68 : 1.57));
      if (mode === "home" && u.progress.value === 1) restore();
    }
  } catch (error) {
    restore();
    requested = mode = "home";
    status.dataset.mode = "error";
    console.error("Scene Director", error);
  }
  return result;
});
