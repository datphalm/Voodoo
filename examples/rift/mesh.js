"use strict";

// A local OBJ becomes an array of sculptures along the full 24π span of
// Blender's Bend modifier. No material files or other resources are opened.
const RiftMesh = (() => {
  const length = 24*Math.PI;
  const limit = 120000;
  function readOBJ(text) {
    const fail = () => { throw new Error("Unsupported OBJ geometry"); };
    if (typeof text !== "string" || text.length>8*1024*1024) fail();
    const positions=[], faces=[];
    const low=[Infinity,Infinity,Infinity], high=[-Infinity,-Infinity,-Infinity];
    const materials=new Map();
    const ids=[16,18,19,17,14,21,13,5,8,15,20];
    let mat=null;
    for (let line of text.split(/\r?\n/)) {
      if (line.length>16384) fail();
      line=line.split("#",1)[0].trim();
      if (!line) continue;
      const [op,...parts]=line.split(/\s+/);
      if (op==="v") {
        if (positions.length>=limit || parts.length<3) fail();
        const p=parts.slice(0,3).map(Number);
        if (p.some(n=>!Number.isFinite(n) || Math.abs(n)>1e7)) fail();
        positions.push(p);
      } else if (op==="usemtl") {
        const key=parts.join(" ");
        if (materials.size>=4096 && !materials.has(key)) fail();
        if (!materials.has(key)) materials.set(key,ids[materials.size%ids.length]);
        mat=materials.get(key);
      } else if (op==="f") {
        if (parts.length<3 || parts.length>64 || faces.length+parts.length-2>limit) fail();
        const corners=parts.map(token=>{
          const id=token.split("/",1)[0];
          if (!/^[+-]?\d+$/.test(id)) fail();
          const i=Number(id);
          const p=positions[i<0 ? positions.length+i : i-1];
          if (!p) fail();
          for (let j=0;j<3;j++) {
            low[j]=Math.min(low[j],p[j]);
            high[j]=Math.max(high[j],p[j]);
          }
          return p;
        });
        for (let i=1;i<corners.length-1;i++) faces.push([corners[0],corners[i],corners[i+1],mat]);
      }
    }
    const extent=high.map((n,i)=>n-low[i]);
    if (!faces.length || extent[0]<1e-6 || (extent[1]<1e-6 && extent[2]<1e-6)) fail();
    const scale=Math.min(length*.95/extent[0],8.4/extent[1],12/extent[2]);
    const repeat=Math.max(1,Math.min(18,Math.floor(length*.96/(extent[0]*scale)),Math.floor(180000/faces.length)));
    const v=new Float32Array(faces.length*12*repeat);
    let offset=0;
    const mid=low.map((n,i)=>(n+high[i])*.5);
    for (let j=0;j<repeat;j++) {
      const x0=length*((j+.5)/repeat-.5);
      for (const [a,b,c,material] of faces) {
        const altitude=((a[1]+b[1]+c[1])/3-low[1])/Math.max(1e-6,extent[1]);
        const color=material ?? [18,10,19,16,17,14,15][Math.min(6,Math.max(0,Math.floor(altitude*7)))];
        for (const p of [a,b,c]) {
          v[offset++]=x0+scale*(p[0]-mid[0]);
          v[offset++]=scale*(p[1]-mid[1]);
          v[offset++]=scale*(p[2]-mid[2]);
          v[offset++]=color;
        }
      }
    }
    return {vertices:v, repeat, triangles:faces.length};
  }

  // Bake the same local-space bend as the vertex shader, with Blender Z up.
  // Binary PLY supports RGB per vertex, so one file preserves the palette.
  function ply(v, colors, scene) {
    const points=v.length/4, faces=points/3;
    const head=new TextEncoder().encode([
      "ply","format binary_little_endian 1.0","comment Voodoo Rift",
      "element vertex "+points,"property float x","property float y","property float z",
      "property uchar red","property uchar green","property uchar blue",
      "element face "+faces,"property list uchar int vertex_indices","end_header",""
    ].join("\n"));
    const data=new Uint8Array(head.length+15*points+13*faces);
    data.set(head);
    const view=new DataView(data.buffer);
    let k=head.length;
    const rgb=colors.map(pair=>pair[Number(scene.night)].match(/../g).map(c=>parseInt(c,16)));
    const a=scene.angle*Math.PI/180;
    const r=a ? length/a : 0;
    for (let i=0;i<v.length;i+=4) {
      const [x,y,z,id]=[v[i],v[i+1],v[i+2],v[i+3]];
      view.setFloat32(k,a?(r-y)*Math.sin(x/r):x,true);
      view.setFloat32(k+4,-z,true);
      view.setFloat32(k+8,a?r-(r-y)*Math.cos(x/r):y,true);
      data.set(rgb[id],k+12);
      k+=15;
    }
    for (let i=0;i<points;i+=3) {
      data[k++]=3;
      for (let j=0;j<3;j++,k+=4) view.setInt32(k,i+j,true);
    }
    return data;
  }
  return {readOBJ,ply};
})();
if (typeof module !== "undefined") module.exports=RiftMesh;
