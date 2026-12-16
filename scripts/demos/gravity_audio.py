"""Turn a caption and 84 x 36 cells into mono PCM. No image metadata or decoder."""

from array import array
from io import BytesIO
from math import cos, pi, sin, tau
import sys
import wave

WIDTH, HEIGHT = 84, 36
RAMP = " .:-=+*#%@"
RATE = 8000
HOP = 400  # 50 ms per column
# Five columns per glyph. Bit zero is at the top.
FONT = {
    " ": "0000000000", "A": "7e0909097e", "B": "7f49494936", "C": "3e41414122",
    "D": "7f4141221c", "E": "7f49494941", "F": "7f09090901", "G": "3e4149497a",
    "H": "7f0808087f", "I": "00417f4100", "J": "2040413f01", "K": "7f08142241",
    "L": "7f40404040", "M": "7f020c027f", "N": "7f0408107f", "O": "3e4141413e",
    "P": "7f09090906", "Q": "3e4151215e", "R": "7f09192946", "S": "2649494932",
    "T": "01017f0101", "U": "3f4040403f", "V": "1f2040201f", "W": "7f2018207f",
    "X": "6314081463", "Y": "0304780403", "Z": "6151494543", "0": "3e4551493e",
    "1": "00427f4000", "2": "6251494946", "3": "2241494936", "4": "1814127f10",
    "5": "2745454539", "6": "3e49494932", "7": "0161110907", "8": "3649494936",
    "9": "264949493e", ".": "0060600000", "-": "0808080808", "!": "00005f0000",
    "?": "0201510906",
}


def parse(text):
    lines = text.replace("\r\n", "\n").removesuffix("\n").split("\n")
    if not text.isascii():
        raise ValueError("Use ASCII characters only.")
    title = lines[0].strip(" ").upper()
    if len(title) > 12 or any(c not in FONT for c in title):
        raise ValueError("Use up to 12 letters A-Z, digits, spaces, . - ! ? on line one.")
    if len(lines) != HEIGHT + 1 or any(len(s) > WIDTH or any(c not in RAMP for c in s) for s in lines[1:]):
        raise ValueError(f"Keep {HEIGHT} rows of up to {WIDTH} characters from {RAMP!r}.")
    return title, [line.ljust(WIDTH) for line in lines[1:]]


def levels(text):
    title, rows = parse(text)
    glyphs = b"\0".join(bytes.fromhex(FONT[c]) for c in title)
    caption = glyphs.center(WIDTH, b"\0")
    pixels = [[RAMP.index(c) / (len(RAMP) - 1) for c in row] for row in rows]
    return pixels + [[0.] * WIDTH] * 3 + [
        [float((column >> y) & 1) for column in caption] for y in range(7)
    ]


def synthesize(text):
    # A column is a chord. Brightness sets amplitude. Crossfade adjacent
    # columns on a cosine envelope so sparse edits never click.
    fade = [.5 - .5 * cos(pi * i / HOP) for i in range(HOP)]
    samples = [0.] * ((WIDTH + 5) * HOP)
    for y, row in enumerate(levels(text)):
        pitch = (49 - y) * 39.2 + 1.3 * sin(y * 2.13)
        step = tau * pitch / RATE
        phase = pi * y * (y + 1) / 46
        for x, (a, b) in enumerate(zip([0.] + row, row + [0.])):
            if a == b == 0:
                continue
            start = (x + 2) * HOP
            for i, f in enumerate(fade):
                samples[start + i] += sin(phase + step * (start + i)) * (a + (b - a) * f)
    gain = 13500 / max(1., max(map(abs, samples)))
    pcm = array("h", (round(v * gain) for v in samples))
    if sys.byteorder != "little":
        pcm.byteswap()
    buf = BytesIO()
    with wave.open(buf, "wb") as out:
        out.setparams((1, 2, RATE, 0, "NONE", "not compressed"))
        out.writeframes(pcm.tobytes())
    return buf.getvalue()


if __name__ == "__main__":
    import argparse
    from pathlib import Path

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("sheet", type=Path)
    parser.add_argument("wav", type=Path)
    args = parser.parse_args()
    try:
        data = synthesize(args.sheet.read_text(encoding="ascii"))
        with args.wav.open("xb") as stream:
            stream.write(data)
        print(f"Wrote {args.wav} ({len(data)} bytes)")
    except (OSError, ValueError) as error:
        parser.error(str(error))
