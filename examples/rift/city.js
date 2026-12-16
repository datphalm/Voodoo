"use strict";

// The browser draws the sample mesh independently. The desktop version
// reads the actual post-modifier mesh from Blender's dependency graph.
function cityRenderer(canvas, packed, palette) {
  const gl = canvas.getContext("webgl2", {antialias:true, alpha:true});
  if (!gl) throw Error("WebGL 2");
  const program = gl.createProgram();
  function stage(type, code) {
    const shader = gl.createShader(type);
    gl.shaderSource(shader, "#version 300 es\n" + code);
    gl.compileShader(shader);
    if (!gl.getShaderParameter(shader, gl.COMPILE_STATUS)) throw Error(gl.getShaderInfoLog(shader));
    gl.attachShader(program, shader);
    gl.deleteShader(shader);
  }
  stage(gl.VERTEX_SHADER, `
    layout(location=0) in vec4 vertex;
    uniform vec3 eye, rightV, upV, forwardV;
    uniform vec2 focal;
    uniform float angle, night;
    uniform vec3 dayMap[22], nightMap[22];
    out vec3 rgb, point;
    out float distanceV;
    void main(){
      point=vertex.xyz;
      if(abs(angle)>0.0001){
        float radius=75.398223686/angle;
        float a=point.x/radius;
        float r=radius-point.y;
        point.xy=vec2(r*sin(a),radius-r*cos(a));
      }
      vec3 v=point-eye;
      float z=dot(v,forwardV);
      gl_Position=vec4(focal*vec2(dot(v,rightV),dot(v,upV)),z*1.0002-.040004,z);
      int index=int(vertex.w);
      rgb=mix(dayMap[index],nightMap[index],night);
      distanceV=z;
    }`);
  stage(gl.FRAGMENT_SHADER, `
    precision highp float;
    in vec3 rgb, point;
    in float distanceV;
    out vec4 result;
    uniform float night;
    void main(){
      vec3 norm=normalize(cross(dFdx(point),dFdy(point)));
      float incidence=abs(dot(norm,normalize(vec3(.6,.8,.3))));
      float glow=smoothstep(.47,.92,max(rgb.r,max(rgb.b,rgb.g))) * night;
      vec3 color=rgb*(.77+.28*incidence+.19*glow);
      float fog=smoothstep(30.,105.,distanceV);
      result=vec4(mix(color,vec3(.10,.18,.32),fog*.58),1.);
    }`);
  gl.linkProgram(program);
  if (!gl.getProgramParameter(program, gl.LINK_STATUS)) throw Error(gl.getProgramInfoLog(program));
  gl.useProgram(program);
  const loc = name => gl.getUniformLocation(program, name);
  const raw = new DataView(packed);
  const vertices = new Float32Array(raw.byteLength / 9 * 4);
  for (let i=0, v=0; i<raw.byteLength; i+=9) {
    vertices[v++] = raw.getInt32(i,true)/1000;
    vertices[v++] = raw.getInt16(i+4,true)/1000;
    vertices[v++] = raw.getInt16(i+6,true)/1000;
    vertices[v++] = raw.getUint8(i+8);
  }
  let active=vertices;
  gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
  gl.bufferData(gl.ARRAY_BUFFER, vertices, gl.STATIC_DRAW);
  gl.enableVertexAttribArray(0);
  gl.vertexAttribPointer(0,4,gl.FLOAT,false,0,0);
  ["dayMap","nightMap"].forEach((name,index) => {
    gl.uniform3fv(loc(name+"[0]"),palette.flatMap(row => row[index].match(/../g).map(s => parseInt(s,16)/255)));
  });
  gl.enable(gl.DEPTH_TEST);
  const {sin, cos, PI, min, max, abs} = Math;
  const unit = v => {const len=Math.hypot(...v); return v.map(n => n/len);};
  const minus = (a,b) => a.map((n,i) => n-b[i]);
  const cross = (a,b) => [a[1]*b[2]-a[2]*b[1], a[2]*b[0]-a[0]*b[2], a[0]*b[1]-a[1]*b[0]];
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  let curve=0, dark=1, yaw=0, pitch=0, zoom=1, pointer, fly=false, previous=0, spin=0;
  let frame=0, transition, source=null, split=.5;
  let lift=0, lookingUp=false;
  const pos = t => [sin(t), -cos(t), 0];
  function draw(now) {
    frame=0;
    if (transition) {
      const x=min(1,max(0,(now-transition.start)/transition.duration));
      const t=x*x*(3-2*x);
      curve=transition.from+(transition.to-transition.from)*t;
      dark=transition.old+(transition.night-transition.old)*t;
      if (x===1 || reduced.matches) {
        curve=transition.to;
        dark=transition.night;
        transition=null;
      }
    }
    const dpr=min(2, devicePixelRatio||1);
    const w=Math.round(canvas.clientWidth*dpr), h=Math.round(canvas.clientHeight*dpr);
    if (!w || !h) return;
    if (canvas.width!==w || canvas.height!==h) {canvas.width=w;canvas.height=h;}
    gl.viewport(0,0,w,h);
    gl.clear(gl.COLOR_BUFFER_BIT|gl.DEPTH_BUFFER_BIT);
    // Both passes share the same mesh, orbit controls and flight clock.
    // Scissor only the source pass. The split never changes branch state.
    const dt=min(.08,max(0,(now-previous)/1000));
    if (fly && !reduced.matches) spin=(spin+dt*.29)%(2*PI);
    if (reduced.matches) lift=Number(lookingUp);
    else lift=lookingUp?min(1,lift+dt/1.45):max(0,lift-dt/1.45);
    previous=now;
    render(w,h,curve,dark);
    if (source) {
      const divider=Math.round(w*split);
      gl.enable(gl.SCISSOR_TEST);
      gl.scissor(divider,0,w-divider,h);
      gl.clear(gl.COLOR_BUFFER_BIT|gl.DEPTH_BUFFER_BIT);
      render(w,h,source.angle,Number(source.night));
      gl.disable(gl.SCISSOR_TEST);
    }
    if (transition || (fly && !reduced.matches)) repaint();
  }
  function render(w,h,degrees,lighting) {
    const a=degrees*PI/180, t=abs(degrees)/360;
    const center=t<.001 ? 1 : Math.sign(a)*6*(1-cos(PI*t))/t+1-t;
    const tilt=max(-1.52,min(1.52,pitch+.41-.21*t));
    const az=yaw+.94-.56*t;
    // Give the ends of the long, flat city room, even in portrait views.
    const room=13+15*max(0,1.5-w/h);
    const radius=(38+room*(1-t)**2+7*sin(PI*t))*zoom;
    let eye=[radius*sin(az)*cos(tilt),center+radius*sin(tilt),radius*cos(az)*cos(tilt)];
    let target=[0,center,0], up=[0,1,0], lens=(canvas.clientWidth<490 ? 1.81 : 2.13);
    if (fly) {
      const river=(p,r) => pos(p).map((n,i) => r*n+(i===1?12:0));
      eye=river(spin,10.35);
      // Rotate the camera basis with the river. At the zenith the usual
      // radial up vector would be parallel to the sight line.
      const p=lift*lift*(3-2*lift), tilt=spin+.263+(PI/2-.263)*p;
      target=[eye[0]+cos(tilt),eye[1]+sin(tilt),0];
      up=[-sin(tilt),cos(tilt),0];
      lens=1.32+p*p*1.5;
    }
    const forward=unit(minus(target,eye)), right=unit(cross(forward,up));
    gl.uniform3fv(loc("eye"),eye);
    gl.uniform3fv(loc("rightV"),right);
    gl.uniform3fv(loc("upV"),cross(right,forward));
    gl.uniform3fv(loc("forwardV"),forward);
    gl.uniform2f(loc("focal"),lens*min(w,h)/w,lens*min(w,h)/h);
    gl.uniform1f(loc("angle"),a);
    gl.uniform1f(loc("night"),lighting);
    gl.drawArrays(gl.TRIANGLES,0,active.length/4);
  }
  function repaint() { if (!frame) frame=requestAnimationFrame(draw); }
  new ResizeObserver(repaint).observe(canvas);
  reduced.addEventListener("change",repaint);
  canvas.onpointerdown = e => {
    if (fly || e.button!==0) return;
    canvas.setPointerCapture(e.pointerId);
    pointer={id:e.pointerId, x:e.clientX, y:e.clientY, yaw, pitch};
  };
  canvas.onpointermove = e => {
    if (!pointer || e.pointerId!==pointer.id || fly) return;
    yaw=pointer.yaw+(pointer.x-e.clientX)*.008;
    pitch=max(-1.65,min(1.21,pointer.pitch+(e.clientY-pointer.y)*.008));
    repaint();
  };
  canvas.onlostpointercapture=() => {pointer=null;};
  canvas.addEventListener("wheel",e => {
    if (fly || e.ctrlKey) return;
    e.preventDefault();
    zoom=min(3,max(.32,zoom*Math.exp(e.deltaY*.001)));
    repaint();
  },{passive:false});
  return {
    setModel(model) {
      active=model || vertices;
      gl.bufferData(gl.ARRAY_BUFFER,active,gl.STATIC_DRAW);
      this.reset();
    },
    mesh() {return active;},
    compare(other, fraction) {
      source=other;
      split=fraction;
      repaint();
    },
    scene(degrees, night, animate) {
      fly=false;
      transition=null;
      if (animate && !reduced.matches && (degrees!==curve || dark!==Number(night))) {
        transition={start:performance.now(), duration:degrees===curve?430:1330,
                    from:curve, to:degrees, old:dark, night:Number(night)};
      } else {
        curve=degrees;
        dark=Number(night);
      }
      repaint();
    },
    flight(enabled) {
      if (transition) {curve=transition.to;dark=transition.night;transition=null;}
      fly=enabled;
      lookingUp=false;
      lift=0;
      previous=performance.now();
      repaint();
    },
    lookUp(enabled) {lookingUp=enabled; repaint();},
    reset() {yaw=spin=0; pitch=active===vertices?0:.34; zoom=1; fly=false; repaint();}
  };
}
