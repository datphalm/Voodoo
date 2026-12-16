"""Window layout and the short click-through transition between two demo windows."""

import ctypes as ct
from contextlib import contextmanager
from ctypes import wintypes as wt
import json
from math import cos, log, pi, sin
import random
import time
import urllib.request

from gravity_audio import HEIGHT, WIDTH, RAMP
from scene_director import user_api, wait_for_chrome

user, callback = user_api()
user.SetProcessDPIAware()
user.GetWindowRect.argtypes = (wt.HWND, ct.POINTER(wt.RECT))
user.SetWindowPos.argtypes = (wt.HWND, wt.HWND, ct.c_int, ct.c_int, ct.c_int, ct.c_int, wt.UINT)
user.ShowWindow.argtypes = (wt.HWND, ct.c_int)
user.PostMessageW.argtypes = (wt.HWND, wt.UINT, wt.WPARAM, wt.LPARAM)
def owner(hwnd):
    pid = wt.DWORD()
    user.GetWindowThreadProcessId(hwnd, ct.byref(pid))
    return pid.value


def find(pid):
    for _ in range(180):
        candidates = []

        @callback
        def visit(hwnd, _):
            if owner(hwnd) == pid and user.IsWindowVisible(hwnd):
                name = ct.create_unicode_buffer(128)
                user.GetClassNameW(hwnd, name, 128)
                if name.value.startswith("Chrome_WidgetWin_"):
                    candidates.append(hwnd)
            return True

        user.EnumWindows(visit, 0)
        if len(candidates) == 1:
            return candidates[0]
        time.sleep(.08)
    raise RuntimeError("Cannot identify a unique demo window")


def close_tab(browser, tab, url):
    local = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    api = f"http://127.0.0.1:{int(browser['port'])}/json/"
    try:
        with local.open(api + "list", timeout=2) as response:
            if any(t["id"] == tab and t.get("url") == url for t in json.load(response)):
                with local.open(api + "close/" + tab, timeout=2) as response:
                    response.read()
    except OSError:
        pass
    wait_for_chrome(browser["pid"])


def close_code(hwnd, pid):
    if owner(hwnd) == pid:
        user.PostMessageW(hwnd, 0x10, 0, 0)  # WM_CLOSE. Leave any save prompt to the user.
        if not wait_for_chrome(pid):
            print("Check the disposable editor for unsaved changes before closing it.", flush=True)


def screen():
    area = wt.RECT()
    if not user.SystemParametersInfoW(48, 0, ct.byref(area), 0):
        raise OSError("No primary work area")
    return area.right, area.bottom


def zoom():
    w, h = screen()
    scale = min((w * .5 - 20) / 964, (h - 50) / 885, 1.45)
    return round(log(max(.45, scale / (user.GetDpiForSystem() / 96)), 1.2), 2)


def arrange(source, dest):
    w, h = screen()
    gap = max(10, w // 80)
    for win, x in ((dest, w//2 + gap), (source, gap)):
        user.ShowWindow(win, 9)
        user.SetWindowPos(win, None, x, gap, w//2-2*gap, h-2*gap, 0x0040)
    return [(win, owner(win)) for win in (source, dest)]


def active(handles):
    return all(pid and owner(win) == pid and user.IsWindowVisible(win) for win, pid in handles)


def position(hwnd):
    rect = wt.RECT()
    if not user.GetWindowRect(hwnd, ct.byref(rect)):
        raise OSError("Window closed")
    return rect.left, rect.top


# A single off-screen bitmap keeps thousands of small text calls out of
# the window manager. No screenshot, keyboard hook or focus change.
def bind(fn, result, *types):
    fn.argtypes, fn.restype = types, result
    return fn


def present(hwnd, dc, size, bits):
    point = wt.POINT(0, 0)
    if not user.UpdateLayeredWindow(hwnd, None, ct.byref(point), ct.byref(size),
                                    dc, ct.byref(point), 0, None, 1):  # ULW_COLORKEY
        raise ct.WinError()


@contextmanager
def layer(width, height, pixel_size):
    """Create one short-lived transparent, non-interactive Win32 popup."""
    from contextlib import ExitStack
    import struct

    gdi = ct.WinDLL("gdi32")
    H, I, S = wt.HANDLE, ct.c_int, wt.LPCWSTR
    create = bind(user.CreateWindowExW, H, wt.DWORD, S, S, wt.DWORD, I, I, I, I, H, H, H, H)
    bind(user.UpdateLayeredWindow, wt.BOOL, H, H, H, H, H, H, wt.DWORD, H, wt.DWORD)
    select = bind(gdi.SelectObject, H, H, H)
    release = bind(gdi.DeleteObject, I, H)
    create_bitmap = bind(gdi.CreateDIBSection, H, H, H, I, ct.POINTER(H), H, I)
    create_font = bind(gdi.CreateFontW, H, *([I]*13), S)
    color = bind(gdi.SetTextColor, wt.DWORD, H, wt.DWORD)
    class Text(ct.Structure):
        _fields_ = [("x", I), ("y", I), ("count", I), ("text", S),
                    ("flags", I), ("clip", wt.RECT), ("dx", H)]

    draw = bind(gdi.PolyTextOutW, I, H, ct.POINTER(Text), I)
    batches = {}
    msg = wt.MSG()
    size = wt.SIZE(width, height)
    bits = H()
    info = struct.pack("<IiiHHIIiiII", 40, width, -height, 1, 32, 0, 0, 0, 0, 0, 0)

    def checked(handle):
        if not handle:
            raise ct.WinError()
        return handle

    with ExitStack() as stack:
        # WS_EX_LAYERED | NOACTIVATE | TRANSPARENT | TOOLWINDOW | TOPMOST
        hwnd = checked(create(0x080800A8, "STATIC", "", 0x80000000, 0, 0, width, height, None, None, None, None))
        stack.callback(bind(user.DestroyWindow, I, H), hwnd)
        dc = checked(bind(gdi.CreateCompatibleDC, H, H)(None))
        stack.callback(bind(gdi.DeleteDC, I, H), dc)
        bitmap = checked(create_bitmap(dc, info, 0, ct.byref(bits), None, 0))
        stack.callback(release, bitmap)
        stack.callback(select, dc, checked(select(dc, bitmap)))
        font = checked(create_font(-pixel_size, 0, 0, 0, 700, 0, 0, 0, 1, 0, 0, 4, 0, "Consolas"))
        stack.callback(release, font)
        stack.callback(select, dc, checked(select(dc, font)))
        bind(gdi.SetBkMode, I, H, I)(dc, 1)
        bind(gdi.SetTextAlign, I, H, I)(dc, 6)
        user.ShowWindow(hwnd, 4)

        def frame(dots):
            ct.memset(bits, 0, width*height*4)
            if not batches:
                # Each glyph keeps its color throughout the animation.
                dots = list(dots)
                for char, rgb, _, _ in dots:
                    batches.setdefault(rgb, []).append(char)
                for rgb, chars in batches.items():
                    batches[rgb] = (Text * len(chars))(*(Text(0, 0, 1, c) for c in chars))
            offsets = dict.fromkeys(batches, 0)
            for _, rgb, x, y in dots:
                entry = batches[rgb][offsets[rgb]]
                entry.x, entry.y = round(x), round(y - pixel_size*.56)
                offsets[rgb] += 1
            for rgb, batch in batches.items():
                color(dc, rgb)
                if not draw(dc, batch, len(batch)):
                    raise ct.WinError()
            gdi.GdiFlush()
            present(hwnd, dc, size, bits)
            while user.PeekMessageW(ct.byref(msg), wt.HWND(hwnd), 0, 0, 1):
                user.DispatchMessageW(ct.byref(msg))
        yield frame


def fly(data, handles, start_flight, land):
    """Keep the glyphs in screen coordinates as either window moves."""
    if data["reduced"] or not active(handles):
        start_flight()
        land()
        return
    src, dst = [win for win, _ in handles]
    left, top = position(src)
    x0, y0 = position(dst)
    width, height = screen()
    if width * height > 16777216:
        start_flight()
        land()
        return
    x, y, w, h = data["source"]
    tx, ty, tw, th = data["target"]
    size = max(w, h)
    across = abs(tx+tw/2-x-w/2) >= abs(ty+th/2-y-h/2)
    rng = random.Random(42)
    dots = []
    colors = [0, 0x8B6542, 0xB28850, 0xD0AE5A, 0xD9CE6E, 0xDFEC78,
              0xDCFF97, 0xE2FFCE, 0xC5F8FF, 0xFFFFFF]
    for r, line in enumerate(data["lines"]):
        for c, glyph in enumerate(line):
            if glyph == " ":
                continue
            u, v = (c+.5)/WIDTH, (r+.5)/HEIGHT
            edge = u if across else v
            if (tx < x if across else ty < y):
                edge = 1 - edge
            dots.append((glyph, colors[RAMP.index(glyph)], u-.5, v-.5, .38*(1-edge)+rng.random()*.13,
                         rng.uniform(-1,1), rng.uniform(-1,1)))

    def glyphs(t):
        a,b = position(src)
        d,e = position(dst)
        cx, cy = x+w/2+a-left, y+h/2+b-top
        dx, dy = tx+tw/2+d-x0, ty+th/2+e-y0
        for glyph, rgb, u, v, delay, bend, jitter in dots:
            f = min(1., max(0., (t-delay)/.6))
            step = f*f*(3-2*f)
            spread = sin(pi*f)
            # Fold both grids through a narrow rotating stream.
            center_x = cx + (dx-cx)*step
            center_y = cy + (dy-cy)*step
            rx = u*(size+(tw-size)*step)
            ry = v*(size+(th-size)*step)
            angle = (1.95 + .44*bend)*spread
            scale = (1-.82*spread**2)*(1+.68*jitter*spread)
            px = center_x + scale*(rx*cos(angle)-ry*sin(angle))
            py = center_y + scale*(rx*sin(angle)+ry*cos(angle))
            yield glyph, rgb, px, py

    with layer(width, height, max(9, round(th/HEIGHT*.91))) as frame:
        start_flight()
        start = time.perf_counter()
        landed = None
        while active(handles):
            now = time.perf_counter()
            t = (now-start)/2.7
            frame(glyphs(t))
            if landed is None and t >= 1.07:
                land()
                landed = now
            if landed is not None and now-landed >= .36:
                break
            time.sleep(max(.001, 1/60-(time.perf_counter()-now)))
