// Short-time Fourier transform. The input is a mono 8 kHz waveform.
// Use a 64 ms Hann window and a 4 ms hop, independent of the image grid.
export function magnitudes(samples) {
  const n = 512, hop = 32, height = n/4, width = Math.ceil(samples.length / hop);
  const column = new Float64Array(n), imaginary = new Float64Array(n);
  const window = Float64Array.from(column, (_, i) => .5 - .5 * Math.cos(2 * Math.PI * i / n));
  const energy = new Float32Array(width * height);
  for (let x = 0; x < width; x++) {
    imaginary.fill(0);
    for (let i = 0, j = 0; i < n; i++) {
      column[j] = window[i] * (samples[x * hop + i - n/2] || 0);
      let bit = n >> 1;
      while (j & bit) { j ^= bit; bit >>= 1; }
      j ^= bit;
    }
    for (let size = 2; size <= n; size *= 2) {
      const half = size / 2;
      for (let k = 0; k < half; k++) {
        const angle = -2 * Math.PI * k / size, c = Math.cos(angle), s = Math.sin(angle);
        for (let i = k; i < n; i += size) {
          const j = i + half;
          const re = c * column[j] - s * imaginary[j], im = s * column[j] + c * imaginary[j];
          column[j] = column[i] - re;
          imaginary[j] = imaginary[i] - im;
          column[i] += re;
          imaginary[i] += im;
        }
      }
    }
    for (let k = 0; k < height; k++) energy[(height-1-k) * width + x] = Math.hypot(column[k], imaginary[k]);
  }
  return {energy, width, height};
}

export function spectrum(samples) {
  const {energy, width, height} = magnitudes(samples);
  const canvas = document.createElement("canvas");
  canvas.width = width;
  canvas.height = height;
  const ctx = canvas.getContext("2d"), pixels = ctx.createImageData(width,height);
  const peak = energy.reduce((a,b) => Math.max(a,b), 1e-7);
  const colors = [[5,7,14],[16,23,63],[40,69,159],[12,172,208],[86,243,212],[255,237,144],[255,255,253]];
  for (let i = 0; i < energy.length; i++) {
    const u = Math.min(5.999, 6.85 * energy[i] / peak), a = Math.floor(u), f = u-a;
    for (let c = 0; c < 3; c++) pixels.data[i*4+c] = colors[a][c]*(1-f) + colors[a+1][c]*f;
    pixels.data[i*4+3] = 255;
  }
  ctx.putImageData(pixels,0,0);
  return canvas;
}
