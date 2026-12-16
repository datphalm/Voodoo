"use strict";

const Gravity = (() => {
  const {data, spectrum} = GravitySignal;
  const {width, height, rate, hop, ramp, font, samples} = data;
  const count = (width + 5) * hop;

  // Match the Python demo's 16-bit PCM, including zero padding and fades.
  function encode(rows, text) {
    if (!/^[A-Za-z0-9 .!?-]{0,12}$/.test(text)) throw Error("signature");
    const letters = [...text.trim().toUpperCase()].map(c => font[c].match(/../g).map(v => parseInt(v,16)));
    const columns = letters.flatMap((letter, i) => i ? [0, ...letter] : letter);
    const offset = Math.floor((width - columns.length)/2);
    const image = rows.map(row => [...row.padEnd(width)].map(c => ramp.indexOf(c)/(ramp.length - 1)));
    for (let y = 0; y < 10; y++) {
      image.push(Array.from({length:width}, (_, i) => y < 3 ? 0 : (columns[i-offset] >> (y-3)) & 1));
    }
    const fade = Array.from({length:hop}, (_, i) => .5 - .5*Math.cos(Math.PI*i/hop));
    const sound = new Float64Array(count);
    image.forEach((row, y) => {
      const pitch = (49-y)*39.2 + 1.3*Math.sin(y*2.13);
      const step = 2*Math.PI*pitch/rate, phase = Math.PI*y*(y+1)/46;
      for (let x=0; x<=width; x++) {
        const a = row[x-1] || 0, b = row[x] || 0;
        if (!a && !b) continue;
        const start = (x+2)*hop;
        for (let i=0; i<hop; i++) {
          sound[start+i] += Math.sin(phase + step*(start+i)) * (a + (b-a)*fade[i]);
        }
      }
    });
    const gain = 13500/sound.reduce((m,x) => Math.max(Math.abs(x),m), 1);
    const bytes = new ArrayBuffer(44 + 2*count), view = new DataView(bytes);
    const tag = (offset, word) => [...word].forEach((c,i) => view.setUint8(offset+i,c.charCodeAt(0)));
    const u16 = (i,x) => view.setUint16(i,x,true), u32 = (i,x) => view.setUint32(i,x,true);
    tag(0,"RIFF"); u32(4,bytes.byteLength-8); tag(8,"WAVEfmt "); u32(16,16);
    u16(20,1); u16(22,1); u32(24,rate); u32(28,2*rate); u16(32,2); u16(34,16);
    tag(36,"data"); u32(40,2*count);
    sound.forEach((value,i) => view.setInt16(44+2*i,Math.round(gain*value),true));
    return bytes;
  }

  function decode(bytes) {
    const view = new DataView(bytes);
    const u16 = i => view.getUint16(i,true), u32 = i => view.getUint32(i,true);
    const word = (i,n) => String.fromCharCode(...new Uint8Array(bytes,i,n));
    if (bytes.byteLength !== 44+2*count || word(0,4) !== "RIFF" || u32(4) !== bytes.byteLength-8 ||
        word(8,8) !== "WAVEfmt " || u32(16) !== 16 || u16(20) !== 1 || u16(22) !== 1 ||
        u32(24) !== rate || u32(28) !== 2*rate || u16(32) !== 2 || u16(34) !== 16 ||
        word(36,4) !== "data" || u32(40) !== 2*count) throw Error("format");
    return Float32Array.from({length:count}, (_, i) => view.getInt16(44+i*2,true)/32768);
  }

  async function photo(file) {
    if (file.size > 12*1024*1024 || !["image/jpeg","image/png"].includes(file.type)) throw Error("image");
    const bitmap = new Image();
    bitmap.src = URL.createObjectURL(file);
    try {
      await bitmap.decode();
      const canvas = document.createElement("canvas");
      canvas.width = width; canvas.height = height;
      const ctx = canvas.getContext("2d");
      ctx.imageSmoothingQuality = "high";
      const size = Math.max(bitmap.naturalWidth,bitmap.naturalHeight);
      const w = width*bitmap.naturalWidth/size, h = height*bitmap.naturalHeight/size;
      ctx.drawImage(bitmap,(width-w)/2,(height-h)/2,w,h);
      const pix = ctx.getImageData(0,0,width,height).data;
      const values = Array.from({length:width*height}, (_,i) => Math.round(
        (.213*pix[4*i]+.715*pix[4*i+1]+.072*pix[4*i+2])*pix[4*i+3]/255));
      const ceiling = [...values].sort((a,b) => b-a)[15] || 255;
      const chars = values.map(v => ramp[Math.round(.6*Math.round(15*Math.min(1,v/ceiling)))]);
      return Array.from({length:height},(_,i) => chars.slice(i*width,(i+1)*width).join(""));
    } finally { URL.revokeObjectURL(bitmap.src); }
  }

  function start() {
    const $ = id => document.getElementById(id);
    const plot = $("plot"), ctx = plot.getContext("2d");
    const sign = $("sign"), save = $("save"), button = $("play");
    const audio = new Audio();
    audio.volume = .28;
    const reduced = matchMedia("(prefers-reduced-motion: reduce)");
    const translations = Array.from(document.querySelectorAll("[data-vi]"), el => [el,el.textContent]);
    let vi = location.hash === "#vi" || (location.hash !== "#en" && navigator.language.startsWith("vi"));
    let kind = "moon", rows = samples.moon.slice(1), url, image, frame, ticket = 0;
    const label = (en,vn) => vi ? vn : en;
    function status(msg, error=false) {
      $("status").classList.toggle("error",error);
      $("status").textContent = msg;
    }
    function update() {
      const name = kind === "wav" ? "WAV" : $(kind).textContent.replace("+ ","");
      $("source").textContent = name.toUpperCase();
      plot.setAttribute("aria-label",label("Audio spectrogram of ","Phổ âm thanh của ")+name);
      for (const k of ["moon","earth","photo"]) $(k).setAttribute("aria-pressed", String(kind === k));
      button.textContent = audio.paused ? label("▶ Play sound","▶ Nghe thử") : label("Ⅱ Pause","Ⅱ Tạm dừng");
    }
    function display() {
      cancelAnimationFrame(frame);
      if (!image) return;
      ctx.drawImage(image,0,0,plot.width,plot.height);
      if (audio.paused || reduced.matches) return;
      const x = Math.round(audio.currentTime*rate/count*plot.width);
      ctx.fillStyle = "rgba(5,7,14,.83)";
      ctx.fillRect(x,0,plot.width-x,plot.height);
      ctx.fillStyle = "#b4ffef";
      ctx.fillRect(x,0,3,plot.height);
      frame = requestAnimationFrame(display);
    }
    function reset() {
      audio.pause();
      if (url) URL.revokeObjectURL(url);
      url = null;
      save.removeAttribute("href");
      save.setAttribute("aria-disabled","true");
      button.disabled = true;
      cancelAnimationFrame(frame);
      ctx.clearRect(0,0,plot.width,plot.height);
      image = null;
    }
    function load(bytes) {
      const samplesOnly = decode(bytes);
      reset();
      image = spectrum(samplesOnly);
      url = URL.createObjectURL(new Blob([bytes], {type:"audio/wav"}));
      audio.src = url;
      save.href = url;
      save.removeAttribute("aria-disabled");
      button.disabled = false;
      sign.disabled = kind === "wav";
      sign.setAttribute("aria-invalid","false");
      if (sign.disabled) sign.value = "";
      update();
      display();
      status(sign.disabled ? label("Reading only the WAV. Choose a photo to edit again.",
        "Đang đọc riêng WAV. Chọn ảnh để ký lại.") : "");
    }
    function refresh() {
      ++ticket;
      if (kind === "wav") return;
      try { load(encode(rows,sign.value)); }
      catch {
        reset();
        sign.setAttribute("aria-invalid","true");
        status(label("Use the characters listed above.","Hãy dùng các ký tự được liệt kê ở trên."),true);
      }
    }
    function translate() {
      document.documentElement.lang = vi ? "vi" : "en";
      $("locale").lang = vi ? "en" : "vi";
      $("locale").textContent = label("Tiếng Việt","English");
      for (const [el,en] of translations) el.textContent = label(en,el.dataset.vi);
      update();
      if (kind !== "wav") refresh();
      else status(label("Reading only the WAV. Choose a photo to edit again.",
                        "Đang đọc riêng WAV. Chọn ảnh để ký lại."));
    }
    function choose(key) {
      kind = key;
      sign.disabled = false;
      sign.value = samples[key][0];
      rows = samples[key].slice(1);
      refresh();
    }
    async function importFile(file, wav) {
      const id = ++ticket;
      if (!file) return;
      try {
        if (wav) {
          if (file.size !== 44 + count*2) throw Error("format");
          const data = await file.arrayBuffer();
          if (id !== ticket) return;
          decode(data);
          kind = "wav";
          load(data);
        } else {
          const next = await photo(file);
          if (id !== ticket) return;
          rows = next;
          kind = "photo";
          sign.disabled = false;
          refresh();
        }
      } catch {
        if (id === ticket) status(wav ? label("Choose a 4.45-second WAV saved by Gravity.",
          "Chọn WAV dài 4,45 giây do Gravity tạo.") : label("Choose a valid PNG or JPEG up to 12 MiB.",
          "Chọn ảnh PNG hoặc JPEG hợp lệ, tối đa 12 MiB."),true);
      }
    }
    for (const key of ["moon","earth"]) $(key).onclick = () => choose(key);
    for (const [control,input] of [["open","sound-file"],["photo","photo-file"]]) {
      $(control).onclick = () => $(input).click();
      $(input).onchange = e => {
        const file = e.target.files[0];
        e.target.value = "";
        importFile(file,control === "open");
      };
    }
    document.addEventListener("dragover", e => e.preventDefault());
    document.addEventListener("drop", e => {
      e.preventDefault();
      const file = e.dataTransfer.files[0];
      if (file) importFile(file,/\.wav$/i.test(file.name));
    });
    $("locale").onclick = () => {vi = !vi; translate();};
    sign.oninput = refresh;
    button.onclick = async () => {
      if (!audio.paused) return audio.pause();
      try {
        await audio.play();
        update();
        display();
        if (matchMedia("(max-width:795px)").matches) plot.scrollIntoView({block:"center"});
      } catch {
        status(label("Playback unavailable. Save the WAV to listen.","Không phát được. Tải WAV để nghe."),true);
      }
    };
    audio.onpause = audio.onended = () => { update(); display(); };
    translate();
  }
  return {encode, decode, start};
})();
if (typeof document !== "undefined") Gravity.start();
