"use strict";

const $ = id => document.getElementById(id);
const labels = {
  head:["Gộp cả thành phố","Merge a city"],
  custom:["Vành đai của bạn","Your own ring"],
  count:["bản sao","copies"],
  model:["Nhập mô hình hoặc xuất bản gộp","Import a model or export the result"],
  format:["OBJ theo trục Y, tối đa 8 MiB. Mô hình được lặp để lấp vành đai. Tệp ở lại trên máy bạn.",
          "Y-up OBJ, up to 8 MiB. Copies fill the ring. Your file stays on your device."],
  load:["Chọn OBJ","Open OBJ"], save:["Xuất PLY","Save PLY"], original:["Thành phố","City"],
  reject:["Cần tệp OBJ có mặt hợp lệ và chiều rộng khác 0, tối đa 8 MiB và 120.000 tam giác.",
          "Choose a valid OBJ with faces and nonzero width, up to 8 MiB and 120,000 triangles."],
  saved:["Đã tạo PLY gồm hình học và màu đỉnh.","PLY created with geometry and vertex colors."],
  triangles:["tam giác mỗi bản","triangles per copy"],
  guide:["Đèn đêm đã bật trên dải phố thẳng. Bấm Gộp để cuộn cả thành phố thành một vành đai.",
         "The night city is flat. Merge orbit into fusion to roll it into a ring."],
  compare:["So sánh","Compare"], day:["Ngày","Day"], dark:["Đêm","Night"],
  split:["Vị trí đường chia","Comparison divider"],
  slide:["Kéo ↔ để xem hai nhánh. Bên trái là nhánh đang sửa, bên phải là nhánh nguồn.",
         "Drag ↔ to compare. Your active branch is on the left, the source on the right."],
  together:["Chọn So sánh rồi Bay dọc sông. Kéo ↔ để chuyển từ ngày sang đêm.",
            "Choose Compare, then Fly the river. Drag ↔ to move between day and night."],
  free:["Chuyển nhánh để so sánh, hoặc tách nhánh và đổi góc uốn theo ý bạn.",
        "Switch branches to compare, or fork one and change the angle."],
  view:["Đặt lại góc nhìn","Reset view"], fly:["Bay dọc sông","Fly the river"], exit:["Ra ngoài","Exit river"],
  sky:["Nhìn lên","Look up"], ahead:["Nhìn thẳng","Look ahead"],
  river:["Bấm Nhìn lên để thấy chính dòng sông này ở ngay trên đầu bạn.",
         "Choose Look up. The river you’re flying over is also above your head."],
  drag:["Kéo để xoay · Cuộn để thu phóng","Drag to orbit · Scroll to zoom"],
  active:["Đang sửa","Editing"],fork:["Tách nhánh","Fork"],angle:["Góc uốn","Bend"],
  night:["Đèn đêm","Night lights"],other:["Lấy từ","Source"],merge:["Gộp","Merge"],
  undo:["Lùi một bước","Rewind"],reset:["Làm lại từ đầu","Start over"],
  note:["Voodoo chạy bộ máy phân nhánh Go ngay trong trình duyệt. WebGL hiển thị mô hình. Trang này chạy ngoại tuyến, độc lập với Blender.",
        "Voodoo’s Go branch engine runs here in WebAssembly. WebGL draws the mesh. This offline page is independent of Blender."],
  how:["Thử tạo xung đột","Try a conflict"],
  instructions:["Chọn opposite ở ô Đang sửa, chọn orbit ở ô Lấy từ rồi bấm Gộp. Hai nhánh sửa cùng góc uốn. Voodoo sẽ giữ cảnh hiện tại. Để thử với góc của bạn, tách nhánh trước khi kéo thanh trượt.",
                "Edit opposite and merge from orbit. Both branches changed the bend angle. Voodoo will keep the current scene. Fork a branch before moving the slider to experiment with your own angle."],
  conflict:["Xung đột. Hai nhánh sửa cùng một thuộc tính. Cảnh được giữ nguyên.",
            "Conflict. Both branches changed the same property. Your scene is unchanged."],
  failed:["Chưa thể thực hiện. Thử làm lại từ đầu.","Could not complete this action. Try starting over."],
  same:["Nhánh hiện tại đã có thay đổi này.","This change is already present."],
  hint:["Sau khi gộp, chọn Bay dọc sông.","Merge orbit and then choose Fly the river."],
  rewind:["Đã lùi một bước.","Stepped back one revision."],
  limit:["Đã ở điểm tách nhánh.","Already at the fork point."],
  parents:["Đã gộp các phiên bản","Merged revisions"],
  ready:["Phiên bản","Revision"],
  total:["tòa nhà","buildings"],
  error:["Cần WebGL 2, WebAssembly và trình duyệt mới. Hãy mở bản đã dựng trong Chrome hoặc Edge.",
         "Open the built file in a recent browser with WebGL 2 and WebAssembly enabled."]
};
let lang=0, renderer, state, flying=false, message="hint", intro=true, custom=null, fileStatus="";
let comparing=false, source=null, sky=false;
const t = key => labels[key][lang];
const command=(op,arg="") => JSON.parse(window.riftCommand(op,String(arg)));

async function unpack(data) {
  const bin=Uint8Array.from(atob(data),c=>c.charCodeAt(0));
  const stream=new Blob([bin]).stream().pipeThrough(new DecompressionStream("gzip"));
  return new Response(stream).arrayBuffer();
}

function flight(next) {
  flying=next;
  sky=false;
  $("sky").hidden=!next;
  $("sky").setAttribute("aria-pressed","false");
  $("resetView").hidden=next;
  $("fly").setAttribute("aria-pressed",String(next));
  $("fly").textContent=t(next?"exit":"fly");
  $("drag").hidden=next;
  renderer.flight(next);
}

function options(id,names,selected) {
  const select=$(id);
  select.replaceChildren(...names.map(name => new Option(name,name)));
  select.value=names.includes(selected) ? selected : names.find(name=>name==="orbit") || names[0];
}

function syncSplit() {
  const percent=Number($("split").value);
  $("curtain").style.setProperty("--cut",percent+"%");
  $("split").setAttribute("aria-valuetext",state.current+" "+percent+"% · "+$("other").value+" "+(100-percent)+"%");
  renderer.compare(comparing?source:null,percent/100);
}

function compare(next) {
  source=command("preview",$("other").value);
  comparing=Boolean(next && source);
  $("compare").setAttribute("aria-pressed",String(comparing));
  $("reference").textContent=$("other").value;
  $("reference").hidden=$("curtain").hidden=!comparing;
  $("fly").disabled=state.scene.angle!==360 || (comparing && source.angle!==360);
  if ($("fly").disabled && flying) flight(false);
  syncSplit();
  describe();
}

function describe() {
  document.documentElement.lang=lang?"en":"vi";
  $("language").textContent=lang?"Tiếng Việt":"English";
  document.querySelectorAll("[data-i]").forEach(el=>{el.textContent=t(el.dataset.i);});
  const twins=!custom && source?.angle===360 && state?.scene.angle===360 && source.night!==state.scene.night;
  const showHint=intro && !custom && $("other").value==="orbit";
  $("guide").textContent=t(flying && !sky?"river":comparing?"slide":twins && !flying?"together":showHint?"guide":"free");
  $("sky").textContent=t(sky?"ahead":"sky");
  $("split").setAttribute("aria-label",t("split"));
  if (source) $("sourceScene").textContent=$("other").value+" · "+source.angle+"° · "+t(source.night?"dark":"day");
  document.querySelector("h1").textContent=t(custom?"custom":"head");
  $("fly").hidden=Boolean(custom);
  $("fileState").dataset.error=String(fileStatus==="reject");
  $("fileState").textContent=fileStatus?t(fileStatus):custom?
    custom.name+" · "+custom.triangles+" "+t("triangles"):"";
  $("fly").textContent=t(flying?"exit":"fly");
  $("count").textContent=(custom? custom.repeat+" "+t("count"):bundle.buildings+" "+t("total"))+"  /  WebGL 2";
  const current=state?.branches.find(b=>b.current);
  if (state) $("city").setAttribute("aria-label", (custom?custom.name:"Rift City")+" · "+state.current+" · "+state.scene.angle+"° · "+(state.scene.night?t("night"):(lang?"Day":"Ban ngày")));
  const key=message==="hint" && !showHint && state?"ready":message;
  let status=t(key);
  if (key==="parents") status+=" · "+current.parents.join(" + ")+" → "+current.head;
  if (key==="ready") status+=" "+current.head+" · "+state.current;
  $("status").textContent=state || message==="error"?status:(lang?"Loading…":"Đang tải…");
  $("status").dataset.error=String(["failed","conflict","error"].includes(message));
}

function update(op,arg="") {
  fileStatus="";
  const head=state?.branches.find(b=>b.current)?.head;
  state=command(op,arg);
  const current=state.branches.find(b=>b.current);
  const names=state.branches.map(b=>b.name);
  intro=op==="list" || op==="reset";
  if (state.error) message=state.conflict?"conflict":"failed";
  else if (intro) message="hint";
  else if (op==="merge" && current.head===head) message="same";
  else if (op==="rewind") message=current.head===head?"limit":"rewind";
  else if (current.parents?.length===2) message="parents";
  else message="ready";

  $("name").textContent=state.current;
  options("current",names,state.current);
  options("other",names.filter(n=>n!==state.current),intro?"orbit":$("other").value);
  $("angle").value=state.scene.angle;
  $("degrees").textContent=state.scene.angle+"°";
  $("light").setAttribute("aria-pressed",String(state.scene.night));
  if (!state.error) {
    flight(false);
    if (intro) {
      renderer.reset();
      $("split").value="50";
      comparing=false;
    }
    if (op==="merge") comparing=false;
    renderer.scene(state.scene.angle,state.scene.night,op!=="angle" && op!=="list");
  }
  compare(comparing);
}

async function boot() {
  $("language").onclick=()=>{lang=1-lang;describe();};
  $("resetView").disabled=$("fly").disabled=true;
  const [module,packed]=await Promise.all([unpack(bundle.wasm),unpack(bundle.triangles)]);
  const go = new Go();
  const {instance}=await WebAssembly.instantiate(module,go.importObject);
  go.run(instance);
  renderer=cityRenderer($("city"),packed,bundle.colors);
  $("load").onclick=()=>$("file").click();
  let selection=0;
  function choose(model) {
    selection++;
    custom=model;
    fileStatus="";
    flight(false);
    renderer.setModel(model?.vertices);
    describe();
  }
  $("original").onclick=()=>choose(null);
  $("file").onchange=async()=>{
    const file=$("file").files[0];
    if (!file) return;
    const token=++selection;
    $("file").value="";
    try {
      if (!/\.obj$/i.test(file.name) || file.size>8*1024*1024) throw Error("OBJ");
      const text=await file.text();
      if (selection!==token) return;
      choose({...RiftMesh.readOBJ(text), name:file.name});
    } catch {
      if (selection===token) {fileStatus="reject";describe();}
    }
  };
  $("save").onclick=()=>{
    const bytes=RiftMesh.ply(renderer.mesh(),bundle.colors,state.scene);
    const link=document.createElement("a");
    link.href=URL.createObjectURL(new Blob([bytes],{type:"application/octet-stream"}));
    link.download="Rift-"+state.current+".ply";
    link.click();
    setTimeout(()=>URL.revokeObjectURL(link.href),30000);
    fileStatus="saved";
    describe();
  };
  $("angle").oninput=()=>{
    flight(false);
    $("degrees").textContent=$("angle").value+"°";
    renderer.scene(Number($("angle").value),state.scene.night,false);
  };
  $("angle").onchange=()=>update("angle",$("angle").value);
  $("current").onchange=()=>update("checkout",$("current").value);
  $("other").onchange=()=>{
    if (message==="conflict" || message==="same") message="ready";
    compare(comparing);
  };
  $("compare").onclick=()=>{
    if (!comparing) $("split").value="50";
    compare(!comparing);
    if (comparing) $("split").focus({preventScroll:true});
  };
  $("split").oninput=syncSplit;
  $("split").onkeydown=e=>{
    if (e.key==="Escape") {compare(false);$("compare").focus();}
  };
  $("merge").onclick=()=>update("merge",$("other").value);
  $("fork").onclick=()=>update("fork");
  $("light").onclick=()=>update("light");
  $("undo").onclick=()=>update("rewind");
  $("reset").onclick=()=>update("reset");
  $("fly").onclick=()=>{flight(!flying);describe();};
  $("sky").onclick=()=>{
    sky=!sky;
    $("sky").setAttribute("aria-pressed",String(sky));
    renderer.lookUp(sky);
    describe();
  };
  $("resetView").onclick=()=>{flight(false);renderer.reset();$("split").value="50";syncSplit();};
  update("list");
  document.querySelector("fieldset").disabled=$("resetView").disabled=false;
}
boot().catch(error=>{message="error";describe();console.error(error);});
