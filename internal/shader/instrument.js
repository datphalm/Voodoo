(() => {
  "use strict";
  const key = Symbol.for("voodoo.shader.v1");
  if (globalThis !== top || globalThis[key]) return true;

  const contexts = new WeakMap(), programs = new WeakMap(), canvases = new Map();
  const active = new Map(), hooks = [], nativeUse = new Map(), nativeGL = new Map();
  const epoch = crypto.getRandomValues(new Uint32Array(1))[0].toString(36);
  let serial = 0, live = true, patches = 0;
  const id = prefix => prefix + (++serial) + "-" + epoch;

  function wrap(proto, name, around) {
    const desc = Object.getOwnPropertyDescriptor(proto, name);
    if (!desc || typeof desc.value !== "function") return;
    const orig = desc.value, call = around(orig);
    function wrapper() { return (live ? call : orig).apply(this, arguments); }
    Object.defineProperty(proto, name, {...desc, value:wrapper});
    hooks.push(() => {
      if (proto[name] === wrapper) Object.defineProperty(proto, name, desc);
    });
  }

  // Weak lookup tables must not pin a discarded document, context or program.
  function remember(map, entry) {
    map.set(entry.id,new WeakRef(entry));
    if (map.size % 128 === 0) {
      for (const [name,ref] of map) if (!ref.deref()) map.delete(name);
    }
  }
  function* alive(map) {
    for (const [name, ref] of map) {
      const entry = ref.deref();
      if (entry) yield entry;
      else map.delete(name);
    }
  }

  function context(gl) {
    let c = contexts.get(gl);
    if (c) return c;
    if (!(gl?.canvas instanceof HTMLCanvasElement) || gl.canvas.ownerDocument !== document) return;
    const kind = gl instanceof CanvasRenderingContext2D ? "2d" :
      globalThis.WebGL2RenderingContext && gl instanceof WebGL2RenderingContext ? "webgl2" :
      globalThis.WebGLRenderingContext && gl instanceof WebGLRenderingContext ? "webgl" : "";
    if (!kind) return;
    c = {
      id:id("c"), kind, gl, draws:0, programs:new Map(), current:null,
      pass:"", clearRgba:[0,0,0,0], fbo:null, xrayActive:false, glState:null
    };
    contexts.set(gl, c);
    remember(canvases,c);
    if (kind !== "2d") c.current = program(c, gl.getParameter(gl.CURRENT_PROGRAM));
    return c;
  }

  function program(c, handle) {
    if (!handle) return null;
    const known = programs.get(handle);
    if (known) return known.c===c ? known : null;
    const gl = c.gl;
    if (!gl.isProgram(handle)) return null;
    const p = {id:id("p"), c, handle, vertex:"", fragment:"", edits:new Map()};
    // Many renderers detach their shaders as soon as linking succeeds.
    for (const s of gl.getAttachedShaders(handle) || []) {
      const stage = gl.getShaderParameter(s, gl.SHADER_TYPE) === gl.VERTEX_SHADER ? "vertex" : "fragment";
      p[stage] = gl.getShaderSource(s) || "";
    }
    programs.set(handle, p);
    remember(c.programs,p);
    return p;
  }

  const types = new Map();
  const constants = (globalThis.WebGL2RenderingContext || globalThis.WebGLRenderingContext)?.prototype;
  function type(name, label, method, width, kind) {
    const code = constants?.[name];
    if (code !== undefined) types.set(code, {label, method:"uniform"+method, width, kind});
  }
  for (const [base, prefix, suffix, label] of [
    ["FLOAT","","f","float"],["INT","i","i","int"],["UNSIGNED_INT","u","ui","uint"],["BOOL","b","i","bool"]
  ]) {
    type(base, label, "1"+suffix, 1, label);
    for (let n=2; n<=4; n++) type(base+"_VEC"+n, prefix+"vec"+n, n+suffix+"v", n, label);
  }
  for (let x=2; x<=4; x++) for (let y=2; y<=4; y++) {
    const dim = x===y ? String(x) : x+"x"+y;
    type("FLOAT_MAT"+dim, "mat"+dim, "Matrix"+dim+"fv", x*y, "matrix");
  }
  for (const [base, prefix] of [["",""],["INT_","i"],["UNSIGNED_INT_","u"]]) {
    for (const [suffix, name] of [["2D","2D"],["CUBE","Cube"],["3D","3D"],["2D_ARRAY","2DArray"]]) {
      type(base+"SAMPLER_"+suffix, prefix+"sampler"+name, "1i", 1, "sampler");
      if (!base) type("SAMPLER_"+suffix+"_SHADOW", "sampler"+name+"Shadow", "1i", 1, "sampler");
    }
  }

  function uniforms(p) {
    if (p.uniforms) return p.uniforms;
    const gl = p.c.gl, count = gl.getProgramParameter(p.handle, gl.ACTIVE_UNIFORMS);
    const list = [];
    for (let i=0; i<count; i++) {
      const {name, type, size} = gl.getActiveUniform(p.handle, i);
      const t = types.get(type), locs = [];
      if (t && t.width*size <= 4096) {
        for (let j=0; j<size; j++) {
          const loc = gl.getUniformLocation(p.handle, name.replace("[0]", "["+j+"]"));
          if (!loc) break;
          locs.push(loc);
        }
      }
      list.push({p, name, type, t, size, locs});
    }
    return p.uniforms = list;
  }

  function read(u) {
    if (u.locs.length !== u.size) return null;
    const patch = u.p.edits.get(u);
    if (patch) return patch.length===1 ? patch[0] : patch.flat();
    const gl = u.p.c.gl, values = [];
    for (const loc of u.locs) {
      const val = gl.getUniform(u.p.handle, loc);
      if (u.t.width > 1) values.push(...val);
      else values.push(val);
    }
    return values.length === 1 ? values[0] : values;
  }

  function encode(u, value) {
    const t = u.t, xs = Array.isArray(value) ? value : [value];
    if (!t || u.locs.length !== u.size || t.width*u.size !== xs.length) throw Error("Uniform shape mismatch or read-only block");
    const units = t.kind==="sampler" && u.p.c.gl.getParameter(u.p.c.gl.MAX_COMBINED_TEXTURE_IMAGE_UNITS);
    for (const n of xs) {
      const valid = t.kind === "bool" ? typeof n === "boolean" || n === 0 || n === 1 :
        t.kind === "float" || t.kind === "matrix" ? Number.isFinite(n) && Number.isFinite(Math.fround(n)) :
        t.kind === "int" ? n === (n|0) : n === (n>>>0) && (!units || n < units);
      if (!valid) throw Error("Invalid "+t.label+" uniform");
    }
    if (t.width===1) return xs;
    const out = [];
    for (let i=0; i<xs.length; i+=t.width) out.push(xs.slice(i,i+t.width));
    return out;
  }

  function write(gl, t, loc, v) {
    if (t.kind === "matrix") gl[t.method](loc, false, v);
    else gl[t.method](loc, v);
  }
  function assign(gl, u, values) {
    for (let i=0; i<u.size; i++) write(gl, u.t, u.locs[i], values[i]);
  }
  function feedback(gl) {
    return gl.TRANSFORM_FEEDBACK_ACTIVE !== undefined && gl.getParameter(gl.TRANSFORM_FEEDBACK_ACTIVE) &&
      !gl.getParameter(gl.TRANSFORM_FEEDBACK_PAUSED);
  }
  function setUniform(u, values) {
    const {c, handle} = u.p, gl = c.gl;
    const prev = gl.getParameter(gl.CURRENT_PROGRAM), use = nativeUse.get(c.kind);
    if (prev === handle) return assign(gl, u, values);
    if (feedback(gl) || prev && gl.getProgramParameter(prev, gl.DELETE_STATUS)) throw Error("Cannot safely change the bound program");
    use.call(gl, handle);
    try { assign(gl, u, values); }
    finally { use.call(gl, prev); }
  }

  // Only the draw call sees the replacement. Application uniform locations,
  // VAOs and the original executable stay valid even on a failed compile.
  function compile(p, fragment) {
    if (!p.vertex) throw Error("Vertex source unavailable; install before page load");
    const gl = p.c.gl, handle = gl.createProgram();
    if (!handle) throw Error("Cannot create shader program");
    try {
      for (const [kind, source] of [[gl.VERTEX_SHADER,p.vertex],[gl.FRAGMENT_SHADER,fragment]]) {
        const s = gl.createShader(kind);
        if (!s) throw Error("Cannot create shader");
        try {
          gl.shaderSource(s, source);
          gl.compileShader(s);
          if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) throw Error(gl.getShaderInfoLog(s) || "GLSL compile error");
          gl.attachShader(handle, s);
        } finally { gl.deleteShader(s); }
      }
      for (let i=0, n=gl.getProgramParameter(p.handle, gl.ACTIVE_ATTRIBUTES); i<n; i++) {
        const {name} = gl.getActiveAttrib(p.handle, i);
        const loc = gl.getAttribLocation(p.handle,name);
        if (loc>=0) gl.bindAttribLocation(handle, loc, name);
      }
      nativeLink.get(p.c.kind).call(gl, handle);
      if (!gl.getProgramParameter(handle, gl.LINK_STATUS)) throw Error(gl.getProgramInfoLog(handle) || "Shader link failed");
      const copies = [], blocks = [], inputs = new Map();
      for (let i=0, n=gl.getProgramParameter(handle, gl.ACTIVE_UNIFORMS); i<n; i++) {
        const info = gl.getActiveUniform(handle,i);
        inputs.set(info.name, info);
      }
      for (const u of uniforms(p)) {
        const input = inputs.get(u.name);
        if (!input) continue;
        if (input.type !== u.type) throw Error("Changed uniform type: "+u.name);
        for (let i=0; i<Math.min(u.locs.length,input.size); i++) {
          const to = gl.getUniformLocation(handle, u.name.replace("[0]", "["+i+"]"));
          if (to) copies.push({t:u.t, from:u.locs[i], to});
        }
      }
      if (p.c.kind==="webgl2") {
        for (let i=0, n=gl.getProgramParameter(handle, gl.ACTIVE_UNIFORM_BLOCKS); i<n; i++) {
          const from = gl.getUniformBlockIndex(p.handle,gl.getActiveUniformBlockName(handle,i));
          if (from!==gl.INVALID_INDEX) blocks.push({from,to:i});
        }
      }
      return {handle, fragment, copies, blocks, drop:() => gl.deleteProgram(handle)};
    } catch (err) {
      gl.deleteProgram(handle);
      throw err;
    }
  }

  function snapshotGLState(gl) {
    if (typeof gl.isEnabled !== "function" || typeof gl.getParameter !== "function") return null;
    const col = gl.getParameter(gl.BLEND_COLOR);
    return {
      depthTest: !!gl.isEnabled(gl.DEPTH_TEST),
      depthMask: !!gl.getParameter(gl.DEPTH_WRITEMASK),
      cull: !!gl.isEnabled(gl.CULL_FACE),
      blend: !!gl.isEnabled(gl.BLEND),
      srcRGB: gl.getParameter(gl.BLEND_SRC_RGB),
      dstRGB: gl.getParameter(gl.BLEND_DST_RGB),
      srcA: gl.getParameter(gl.BLEND_SRC_ALPHA),
      dstA: gl.getParameter(gl.BLEND_DST_ALPHA),
      eqRGB: gl.getParameter(gl.BLEND_EQUATION_RGB),
      eqA: gl.getParameter(gl.BLEND_EQUATION_ALPHA),
      color: col && col.length >= 4 ? [col[0], col[1], col[2], col[3]] : [0, 0, 0, 0]
    };
  }

  function enterXray(c) {
    if (c.xrayActive) return;
    const gl = c.gl, nat = nativeGL.get(c.kind);
    if (!nat || !nat.blendColor || !nat.disable || !nat.enable) return;
    if (!c.glState) {
      c.glState = snapshotGLState(gl);
      if (!c.glState) return;
    }
    nat.disable.call(gl, gl.DEPTH_TEST);
    if (nat.depthMask) nat.depthMask.call(gl, false);
    nat.disable.call(gl, gl.CULL_FACE);
    nat.enable.call(gl, gl.BLEND);
    nat.blendColor.call(gl, 0.08, 0.08, 0.08, 0.08);
    if (nat.blendFunc) nat.blendFunc.call(gl, gl.CONSTANT_ALPHA, gl.ONE);
    if (nat.blendEquation) nat.blendEquation.call(gl, gl.FUNC_ADD);
    c.xrayActive = true;
  }

  function leaveXray(c) {
    if (!c || !c.xrayActive) return;
    const gl = c.gl, nat = nativeGL.get(c.kind), s = c.glState;
    c.xrayActive = false;
    if (!nat || !s) return;
    if (s.depthTest) nat.enable.call(gl, gl.DEPTH_TEST); else nat.disable.call(gl, gl.DEPTH_TEST);
    if (nat.depthMask) nat.depthMask.call(gl, !!s.depthMask);
    if (s.cull) nat.enable.call(gl, gl.CULL_FACE); else nat.disable.call(gl, gl.CULL_FACE);
    if (s.blend) nat.enable.call(gl, gl.BLEND); else nat.disable.call(gl, gl.BLEND);
    if (nat.blendFuncSeparate && s.srcRGB !== undefined && s.dstRGB !== undefined) {
      nat.blendFuncSeparate.call(gl, s.srcRGB, s.dstRGB, s.srcA ?? s.srcRGB, s.dstA ?? s.dstRGB);
    }
    if (nat.blendEquationSeparate && s.eqRGB !== undefined) {
      nat.blendEquationSeparate.call(gl, s.eqRGB, s.eqA ?? s.eqRGB);
    }
    if (nat.blendColor && s.color) {
      nat.blendColor.call(gl, s.color[0], s.color[1], s.color[2], s.color[3]);
    }
  }

  function draw(orig) {
    return function() {
      const c = context(this);
      let callArgs = arguments;
      if (c) {
        c.draws++;
        if (c.kind !== "2d" && c.fbo === null) {
          if (c.pass === "xray") {
            if (!c.xrayActive) enterXray(c);
          } else if (c.pass === "wireframe" && arguments.length > 0) {
            const mode = arguments[0];
            if (mode === this.TRIANGLES) {
              callArgs = Array.prototype.slice.call(arguments);
              callArgs[0] = this.LINES;
            } else if (mode === this.TRIANGLE_STRIP || mode === this.TRIANGLE_FAN) {
              callArgs = Array.prototype.slice.call(arguments);
              callArgs[0] = this.LINE_STRIP;
            }
          }
        }
      }
      const p = c?.current;
      if (!p || (!p.override && !p.edits.size) || this.getParameter(this.CURRENT_PROGRAM) !== p.handle) {
        return orig.apply(this, callArgs);
      }
      for (const [u,values] of p.edits) assign(this, u, values);
      const alt = p.override;
      if (!alt || feedback(this)) return orig.apply(this, callArgs);
      const use = nativeUse.get(c.kind);
      use.call(this, alt.handle);
      try {
        for (const {from,to,t} of alt.copies) write(this,t,to,this.getUniform(p.handle,from));
        for (const {from,to} of alt.blocks) {
          this.uniformBlockBinding(alt.handle,to,this.getActiveUniformBlockParameter(p.handle,from,this.UNIFORM_BLOCK_BINDING));
        }
        return orig.apply(this, callArgs);
      } finally { use.call(this,p.handle); }
    };
  }

  function svg(parent, tag, attrs) {
    const el = document.createElementNS("http://www.w3.org/2000/svg",tag);
    for (const [name,value] of Object.entries(attrs)) el.setAttribute(name,value);
    parent.append(el);
    return el;
  }
  function effect(parent, pass, isWebGL) {
    const name = id("voodoo-filter-");
    const f = svg(parent,"filter",{id:name,x:0,y:0,width:"100%",height:"100%","color-interpolation-filters":"sRGB"});
    const matrix = values => svg(f,"feColorMatrix",{type:"matrix",values:values+" 0 0 0 1 0"});
    switch (pass) {
      case "wireframe":
        if (isWebGL) {
          // GPU wireframe renders true gl.LINES geometry; use a fast GPU color matrix (zero feConvolveMatrix flicker).
          matrix("0.10 0.24 0.08 0 0 0.45 0.98 0.35 0 0.02 0.58 1.18 0.56 0 0.05");
        } else {
          svg(f,"feConvolveMatrix",{order:3,kernelMatrix:"-1 -1 -1 -1 8 -1 -1 -1 -1",preserveAlpha:"true"});
          matrix("0.2 0.4 0.1 0 0.02 1 2 1 0 0.06 1 2 1 0 0.1");
        }
        break;
      case "edge":
        svg(f,"feConvolveMatrix",{order:3,kernelMatrix:"-1 -1 -1 -1 8 -1 -1 -1 -1",preserveAlpha:"true"});
        matrix("0.2 0.4 0.1 0 0.02 1 2 1 0 0.06 1 2 1 0 0.1");
        break;
      case "thermal": {
        matrix("0.21 0.72 0.07 0 0 0.21 0.72 0.07 0 0 0.21 0.72 0.07 0 0");
        const transfer = svg(f,"feComponentTransfer",{});
        svg(transfer,"feFuncR",{type:"table",tableValues:"0.02 0.22 0.87 1 1 1"});
        svg(transfer,"feFuncG",{type:"table",tableValues:"0.01 0.06 0.04 0.4 0.9 1"});
        svg(transfer,"feFuncB",{type:"table",tableValues:"0.12 0.7 0.32 0.02 0.1 0.95"});
        break;
      }
      case "xray":
        if (isWebGL) matrix("0.08 0.18 0.06 0 0 0.30 0.68 0.22 0 0 0.42 0.88 0.44 0 0.01");
        else matrix("-0.2 -0.35 -0.1 0 0.6 -0.3 -0.6 -0.15 0 1 -0.25 -0.5 -0.12 0 1");
        break;
      case "crt": matrix("1.08 0 0 0 -0.04 0 1.22 0 0 -0.02 0 0 1.12 0 -0.05"); break;
      case "tint": matrix("0.6 0.08 0 0 0 0.14 0.86 0.1 0 0.06 0.15 0.22 0.86 0 0.1"); break;
      default: throw Error("Unknown canvas pass");
    }
    return 'url("#'+name+'")';
  }

  function clearCrtOverlay(c) {
    if (c.crtSync) {
      if (typeof window !== "undefined") window.removeEventListener("resize", c.crtSync);
      c.crtSync = null;
    }
    if (c.crtEl) {
      c.crtEl.remove();
      c.crtEl = null;
    }
  }

  function mountCrtOverlay(c) {
    if (typeof document.createElement !== "function" || typeof c.gl.canvas.getBoundingClientRect !== "function") return;
    const el = document.createElement("div");
    el.setAttribute("aria-hidden", "true");
    el.dataset.voodooCrt = c.id;
    const sync = () => {
      const r = c.gl.canvas.getBoundingClientRect();
      el.style.cssText = "position:fixed;pointer-events:none;z-index:2147483645;" +
        "left:" + Math.round(r.left) + "px;top:" + Math.round(r.top) + "px;" +
        "width:" + Math.round(r.width) + "px;height:" + Math.round(r.height) + "px;" +
        "background:repeating-linear-gradient(0deg,transparent 0 2px,rgba(0,0,0,.30) 2px 4px);" +
        "box-shadow:inset 0 0 72px rgba(0,18,12,.45);";
    };
    sync();
    (document.body || document.documentElement).append(el);
    if (typeof window !== "undefined") window.addEventListener("resize", sync);
    c.crtEl = el;
    c.crtSync = sync;
  }

  // SVG filters operate on the compositor output, including tainted 2D
  // canvases, without a framebuffer readback or changes to the draw buffer.
  function paint(c, entries) {
    const canvas = c.gl.canvas, style = canvas.style;
    if (!c.base) {
      const attrs = ["filter","mask-image"].map(name => ({
        name, value:style.getPropertyValue(name), priority:style.getPropertyPriority(name)
      }));
      c.base = {attrs, hadStyle:canvas.hasAttribute("style"), filter:getComputedStyle(canvas).filter};
    }
    const base = c.base;
    c.svg?.remove();
    c.svg = null;
    clearCrtOverlay(c);
    leaveXray(c);
    c.pass = "";
    for (const attr of base.attrs) {
      if (!attr.owned) continue;
      const current = style.getPropertyValue(attr.name), priority = style.getPropertyPriority(attr.name);
      if (current === attr.owned && priority === "important") style.setProperty(attr.name,attr.value,attr.priority);
      else {
        attr.value = current;
        attr.priority = priority;
        if (attr.name === "filter") base.filter = getComputedStyle(canvas).filter;
      }
      attr.owned = "";
    }
    if (!entries.size) {
      if (!base.hadStyle && !style.length) canvas.removeAttribute("style");
      c.base = null;
      return;
    }
    const root = canvas.getRootNode();
    c.svg = svg(root instanceof ShadowRoot ? root : document.documentElement, "svg",
      {width:0,height:0,"aria-hidden":true,style:"position:absolute;pointer-events:none"});
    const filters = [], defs = svg(c.svg, "defs", {});
    if (base.filter !== "none") filters.push(base.filter);
    let crt = false;
    const isWebGL = c.kind !== "2d";
    for (const pass of entries.values()) {
      c.pass = pass;
      filters.push(effect(defs, pass, isWebGL));
      if (pass==="crt") crt = true;
    }
    function own(attr,value) {
      style.setProperty(attr.name,value,"important");
      attr.owned = style.getPropertyValue(attr.name);
    }
    own(base.attrs[0],filters.join(" "));
    // On WebGL/WebGL2, combining SVG filter + CSS mask-image on the live canvas triggers
    // Chromium compositor flicker/dropouts. Use a non-interactive scanline overlay instead.
    if (crt) {
      if (isWebGL) mountCrtOverlay(c);
      else own(base.attrs[1],"repeating-linear-gradient(black 0 2px,rgba(0,0,0,.66) 2px 3px)");
    }
  }

  function change(slot, mod, value) {
    const prev = active.get(slot) || new Map(), entries = new Map(prev);
    if (mod===undefined) entries.clear();
    else if (value===undefined) entries.delete(mod);
    else entries.set(mod,value);
    let last;
    for (const v of entries.values()) last = v;
    if (slot.gl) paint(slot,entries);
    else if (slot.handle) slot.override = last;
    else {
      const p = slot.p, gl = p.c.gl;
      if (gl.isProgram(p.handle)) {
        if (!prev.size) slot.base = slot.locs.map(l => gl.getUniform(p.handle,l));
        setUniform(slot, last || slot.base);
      }
      if (last) p.edits.set(slot,last);
      else { p.edits.delete(slot); slot.base = null; }
    }
    if (slot.handle) {
      for (const [owner,alt] of prev) if (entries.get(owner) !== alt) alt.drop();
    }
    patches += entries.size - prev.size;
    if (entries.size) active.set(slot,entries);
    else active.delete(slot);
  }

  function forget(p) {
    if (!p) return;
    if (active.has(p)) change(p);
    for (const u of p.edits.keys()) {
      if (p.c.current===p && p.c.gl.getParameter(p.c.gl.CURRENT_PROGRAM)===p.handle) {
        assign(p.c.gl,u,u.base);
      }
      patches -= active.get(u).size;
      active.delete(u);
    }
    programs.delete(p.handle);
    p.c.programs.delete(p.id);
    if (p.c.current===p) p.c.current = null;
  }

  function apply(arg) {
    const c = canvases.get(arg.canvas)?.deref();
    if (!c) throw Error("Unknown canvas");
    const p = c.programs.get(arg.program)?.deref();
    if (!arg.pass && (!p || !c.gl.isProgram(p.handle) || c.gl.getProgramParameter(p.handle,c.gl.DELETE_STATUS) || !c.gl.getProgramParameter(p.handle,c.gl.LINK_STATUS))) {
      throw Error("Unknown or unlinked shader program");
    }
    const slot = arg.pass ? c : arg.fragment ? p : uniforms(p).find(u => u.name === arg.uniform);
    if (!slot) throw Error("Unknown uniform");
    if (patches>=256 && !active.get(slot)?.has(arg.mod)) throw Error("Shader patch limit reached");
    const value = arg.pass || (arg.fragment ? compile(p,arg.fragment) : encode(slot,arg.value));
    change(slot,arg.mod,value);
    return true;
  }

  function undo(mod) {
    for (const [slot,entries] of active) {
      if (mod===undefined || entries.has(mod)) change(slot,mod);
    }
    return true;
  }

  function inspect() {
    const result = [];
    let bytes = 0;
    const reserve = n => {
      bytes += n;
      if (bytes > (4<<20)) throw Error("Shader inventory exceeds inspection limit");
    };
    for (const c of alive(canvases)) {
      const {gl, id, kind, draws} = c, {width,height} = gl.canvas;
      reserve(128);
      const list = [];
      for (const p of alive(c.programs)) {
        if (!gl.isProgram(p.handle)) { forget(p); continue; }
        if (!gl.getProgramParameter(p.handle, gl.LINK_STATUS)) continue;
        const fragment = p.override?.fragment ?? p.fragment;
        reserve(p.vertex.length + fragment.length + 64);
        const items = [];
        for (const u of uniforms(p)) {
          reserve(u.name.length + 64 + u.locs.length*(u.t?.width || 1)*16);
          items.push({name:u.name, type:u.t?.label || "0x"+u.type.toString(16), size:u.size, value:read(u)});
        }
        list.push({id:p.id,vertex:p.vertex,fragment,uniforms:items});
      }
      result.push({id,kind,width,height,draws,programs:list});
    }
    return result;
  }

  function close() {
    undo();
    live = false;
    while (hooks.length) hooks.pop()();
    canvases.clear();
    delete globalThis[key];
    return true;
  }

  const nativeLink = new Map();
  try {
    wrap(HTMLCanvasElement.prototype,"getContext",orig => function() {
      const gl = orig.apply(this,arguments);
      if (gl) context(gl);
      return gl;
    });
    for (const name of ["clearRect","fill","stroke","fillRect","strokeRect","fillText","strokeText","drawImage","putImageData"]) {
      wrap(CanvasRenderingContext2D.prototype,name,draw);
    }
    for (const [kind, cls] of [["webgl",globalThis.WebGLRenderingContext],["webgl2",globalThis.WebGL2RenderingContext]]) {
      if (!cls) continue;
      const proto = cls.prototype;
      nativeUse.set(kind,proto.useProgram);
      nativeLink.set(kind,proto.linkProgram);
      nativeGL.set(kind, {
        enable: proto.enable,
        disable: proto.disable,
        depthMask: proto.depthMask,
        blendFunc: proto.blendFunc,
        blendFuncSeparate: proto.blendFuncSeparate,
        blendEquation: proto.blendEquation,
        blendEquationSeparate: proto.blendEquationSeparate,
        blendColor: proto.blendColor,
        clearColor: proto.clearColor
      });
      if (typeof proto.bindFramebuffer === "function") {
        wrap(proto, "bindFramebuffer", orig => function(target, fb) {
          const c = context(this);
          if (c && (target === this.FRAMEBUFFER || target === this.DRAW_FRAMEBUFFER)) {
            c.fbo = fb || null;
            if (c.xrayActive && c.fbo !== null) leaveXray(c);
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.enable === "function") {
        wrap(proto, "enable", orig => function(cap) {
          const c = context(this);
          if (c && c.glState) {
            if (cap === this.DEPTH_TEST) { c.glState.depthTest = true; if (c.xrayActive) return; }
            else if (cap === this.CULL_FACE) { c.glState.cull = true; if (c.xrayActive) return; }
            else if (cap === this.BLEND) { c.glState.blend = true; if (c.xrayActive) return; }
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.disable === "function") {
        wrap(proto, "disable", orig => function(cap) {
          const c = context(this);
          if (c && c.glState) {
            if (cap === this.DEPTH_TEST) { c.glState.depthTest = false; if (c.xrayActive) return; }
            else if (cap === this.CULL_FACE) { c.glState.cull = false; if (c.xrayActive) return; }
            else if (cap === this.BLEND) { c.glState.blend = false; if (c.xrayActive) return; }
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.depthMask === "function") {
        wrap(proto, "depthMask", orig => function(flag) {
          const c = context(this);
          if (c && c.glState) {
            c.glState.depthMask = !!flag;
            if (c.xrayActive) return;
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.blendFunc === "function") {
        wrap(proto, "blendFunc", orig => function(s, d) {
          const c = context(this);
          if (c && c.glState) {
            c.glState.srcRGB = c.glState.srcA = s;
            c.glState.dstRGB = c.glState.dstA = d;
            if (c.xrayActive) return;
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.blendFuncSeparate === "function") {
        wrap(proto, "blendFuncSeparate", orig => function(sr, dr, sa, da) {
          const c = context(this);
          if (c && c.glState) {
            c.glState.srcRGB = sr; c.glState.dstRGB = dr; c.glState.srcA = sa; c.glState.dstA = da;
            if (c.xrayActive) return;
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.blendEquation === "function") {
        wrap(proto, "blendEquation", orig => function(m) {
          const c = context(this);
          if (c && c.glState) {
            c.glState.eqRGB = c.glState.eqA = m;
            if (c.xrayActive) return;
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.blendEquationSeparate === "function") {
        wrap(proto, "blendEquationSeparate", orig => function(mr, ma) {
          const c = context(this);
          if (c && c.glState) {
            c.glState.eqRGB = mr; c.glState.eqA = ma;
            if (c.xrayActive) return;
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.blendColor === "function") {
        wrap(proto, "blendColor", orig => function(r, g, b, a) {
          const c = context(this);
          if (c && c.glState) {
            c.glState.color = [r, g, b, a];
            if (c.xrayActive) return;
          }
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.clearColor === "function") {
        wrap(proto, "clearColor", orig => function(r, g, b, a) {
          const c = context(this);
          if (c) c.clearRgba = [r, g, b, a];
          return orig.apply(this, arguments);
        });
      }
      if (typeof proto.clear === "function") {
        wrap(proto, "clear", orig => function(mask) {
          const c = context(this);
          if (c && (c.pass === "xray" || c.pass === "wireframe") && c.fbo === null) {
            const setClear = nativeGL.get(c.kind)?.clearColor;
            if (setClear) {
              if (c.pass === "xray") setClear.call(this, 0.02, 0.05, 0.11, 1.0);
              else setClear.call(this, 0.015, 0.035, 0.07, 1.0);
              try { return orig.apply(this, arguments); }
              finally { setClear.apply(this, c.clearRgba); }
            }
          }
          return orig.apply(this, arguments);
        });
      }
      wrap(proto,"linkProgram",orig => function(handle) {
        const c = context(this), old = programs.get(handle);
        const bound = c && c.current && c.current === old;
        if (old && old.c===c) forget(old);
        orig.apply(this,arguments);
        if (c) {
          const p = program(c,handle);
          if (bound) c.current = p;
        }
      });
      wrap(proto,"useProgram",orig => function(handle) {
        orig.apply(this,arguments);
        const c = context(this);
        if (c) c.current = program(c,handle);
      });
      wrap(proto,"deleteProgram",orig => function(handle) {
        const p = programs.get(handle);
        if (p && p.c.gl===this) forget(p);
        orig.apply(this,arguments);
      });
      for (const name of ["drawArrays","drawElements","drawArraysInstanced","drawElementsInstanced","drawRangeElements"]) {
        wrap(proto,name,draw);
      }
    }
    const discover = objects => { for (const gl of objects) context(gl); };
    Object.defineProperty(globalThis,key,{value:Object.freeze({apply,undo,inspect,close,discover}),configurable:true});
    return true;
  } catch (err) {
    close();
    throw err;
  }
})()
