"""Run the unmodified Three.js r187 example with the local Scene Director mod."""

import argparse
import ctypes
import hashlib
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
from contextlib import contextmanager
from functools import lru_cache
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
MOD = ROOT / "mods" / "scene-director"
EXAMPLE = "examples/webgl_animation_keyframes.html"
UPSTREAM = "https://raw.githubusercontent.com/mrdoob/three.js/r187/"
FILES = json.loads(Path(__file__).with_name("three-r187.json").read_text(encoding="utf-8"))
TYPES = {".js": "text/javascript", ".wasm": "application/wasm",
         ".html": "text/html", ".css": "text/css", ".glb": "model/gltf-binary"}
LIMIT = 12 * 1024 * 1024


def fetch(cache, offline=False):
    """Hash both downloads and cache hits. Serve the verified bytes only."""
    assets = {}
    for name, digest in FILES.items():
        path = cache / name
        if not path.resolve().is_relative_to(cache.resolve()):
            raise ValueError("Unexpected path outside the Three.js cache")
        if path.is_file() and path.stat().st_size <= LIMIT:
            data = path.read_bytes()
        elif path.exists():
            raise ValueError(f"Invalid cache entry {path}")
        elif offline:
            raise ValueError(f"{name} missing from {cache}. Run once without --offline.")
        else:
            print(f"Downloading {name}", flush=True)
            with urllib.request.urlopen(UPSTREAM + name, timeout=35) as response:
                data = response.read(LIMIT + 1)
        if len(data) > LIMIT or hashlib.sha256(data).hexdigest() != digest:
            raise ValueError(f"Unexpected Three.js file {path}. Check the file or use a fresh --cache.")
        if not path.exists():
            path.parent.mkdir(parents=True, exist_ok=True)
            with path.open("xb") as dest:
                dest.write(data)
        assets["/" + name] = data
    return assets


def mod_assets():
    # Freeze the exact bytes served to Chrome. The CLI independently verifies
    # the full package (including this file) before applying mod.js.
    data = (MOD / "particles.js").read_bytes()
    lock = json.loads((MOD / "voodoo.lock").read_text(encoding="utf-8"))
    if hashlib.sha256(data).hexdigest() != lock["files"]["particles.js"]:
        raise ValueError("particles.js does not match the Scene Director lock")
    return {"/voodoo/particles.js": data}


@contextmanager
def serve(assets):
    ready = threading.Event()

    class Example(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            if self.headers.get("Host") != address or self.path not in assets:
                self.send_error(404)
                return
            body = assets[self.path]
            self.send_response(200)
            self.send_header("Content-Type", TYPES.get(Path(self.path).suffix, "text/plain"))
            self.send_header("Content-Length", str(len(body)))
            self.send_header("X-Content-Type-Options", "nosniff")
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(body)
            # The stock loader only starts this request after creating its canvas.
            if self.path.endswith("/LittlestTokyo.glb"):
                ready.set()

    with ThreadingHTTPServer(("127.0.0.1", 0), Example) as http:
        address = f"127.0.0.1:{http.server_port}"
        thread = threading.Thread(target=http.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://{address}/{EXAMPLE}", ready
        finally:
            http.shutdown()
            thread.join()


@lru_cache(maxsize=1)
def user_api():
    """Configure the Win32 calls once, including pointer-sized window handles."""
    from ctypes import wintypes as wt
    user = ctypes.WinDLL("user32")
    callback = ctypes.WINFUNCTYPE(wt.BOOL, wt.HWND, wt.LPARAM)
    user.EnumWindows.argtypes = (callback, wt.LPARAM)
    user.EnumChildWindows.argtypes = (wt.HWND, callback, wt.LPARAM)
    user.GetWindowThreadProcessId.argtypes = (wt.HWND, ctypes.POINTER(wt.DWORD))
    user.IsWindowVisible.argtypes = (wt.HWND,)
    for fn in (user.GetWindowTextW, user.GetClassNameW):
        fn.argtypes = (wt.HWND, wt.LPWSTR, ctypes.c_int)

    return user, callback


def find_editor(filename):
    """Match only a visible edit control under the randomly named scratch tab."""
    from ctypes import wintypes as wt
    user, callback = user_api()

    def label(hwnd, getter):
        buf = ctypes.create_unicode_buffer(512)
        getter(hwnd, buf, len(buf))
        return buf.value

    matches = []

    @callback
    def child(hwnd, _):
        if user.IsWindowVisible(hwnd) and label(hwnd, user.GetClassNameW).lower() in (
                "edit", "richeditd2dpt", "richedit50w"):
            pid = wt.DWORD()
            user.GetWindowThreadProcessId(hwnd, ctypes.byref(pid))
            matches.append((pid.value, hwnd))
        return True

    @callback
    def window(hwnd, _):
        if label(hwnd, user.GetClassNameW) == "Notepad":
            title = label(hwnd, user.GetWindowTextW).lstrip("* ").split(" - ", 1)[0]
            if title in (filename.name, filename.stem) and user.IsWindowVisible(hwnd):
                user.EnumChildWindows(hwnd, child, 0)
        return True

    user.EnumWindows(window, 0)
    return matches[0] if len(matches) == 1 else None


def pick_node(nodes):
    fields = [n["id"] for n in nodes if n["role"] in ("document", "edit")
              and n["id"].startswith("uia/")]
    if len(fields) != 1:
        raise ValueError("Cannot select a unique Notepad editor. Run without --notepad for keyboard mode.")
    return fields[0]


def connect_editor(cli, tab, document):
    for _ in range(100):
        editor = find_editor(document)
        if editor:
            break
        time.sleep(.1)
    else:
        raise ValueError("Cannot locate the scratch editor. Run without --notepad for keyboard mode.")
    pid, hwnd = editor
    scope = ["--pid", str(pid), "--hwnd", str(hwnd)]
    node = pick_node(cli("uia", "tree", *scope))
    if find_editor(document) != editor:
        raise ValueError("The selected Notepad tab changed.")
    result = cli("uia", "query", *scope, "--values", "--commands", node, "--command-set", "scene",
                 "--app", "chrome", "--isolated", "--tab", tab)
    if not result.get("listening"):
        raise RuntimeError("The Notepad connection did not start.")
    return editor


def select_tab(browser, url, profile):
    targets = [t for t in browser["targets"] if t["url"] == url]
    if (not browser["isolated"] or browser.get("reused") or len(targets) != 1
            or not Path(browser["userDataDir"]).resolve().is_relative_to(profile.resolve())):
        raise ValueError("Expected a fresh isolated Chrome profile with the example tab.")
    return targets[0]["id"]


def wait_for_chrome(pid):
    """Give the disposable profile time to flush. Never terminate another tab."""
    from ctypes import wintypes as wt
    kernel = ctypes.WinDLL("kernel32")
    kernel.OpenProcess.argtypes = (wt.DWORD, wt.BOOL, wt.DWORD)
    kernel.OpenProcess.restype = wt.HANDLE
    kernel.WaitForSingleObject.argtypes = (wt.HANDLE, wt.DWORD)
    kernel.CloseHandle.argtypes = (wt.HANDLE,)
    handle = kernel.OpenProcess(0x00100000, False, pid)  # SYNCHRONIZE
    if handle:
        try:
            return kernel.WaitForSingleObject(handle, 5000) == 0
        finally:
            kernel.CloseHandle(handle)
    return True


def run_demo(cli, profile, url, ready, notepad, seconds):
    import msvcrt

    cli("verify", MOD)
    browser = cli("attach", "chrome", "--isolated", "--port", "0", "--url", url,
                  "--", "--no-first-run", "--no-default-browser-check", "--disable-background-mode")
    tab = select_tab(browser, url, profile)
    local = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    api = f"http://127.0.0.1:{int(browser['port'])}/json/"

    def has_example():
        try:
            with local.open(api + "list", timeout=2) as response:
                return any(t["id"] == tab and t.get("url") == url for t in json.load(response))
        except OSError:
            return False

    try:
        if not ready.wait(25):
            raise RuntimeError("Chrome did not load the scene. Check WebGL 2 and hardware acceleration.")
        cli("apply", MOD, "chrome", "--isolated", "--lock", "--tab", tab)
        try:
            print("Drag to orbit. In Chrome use 1 wire, 2 dust, 3 heart, 4 voodoo, 0 home.")
            if notepad:
                # Keep the user's edits outside the disposable Chrome profile.
                with tempfile.NamedTemporaryFile(prefix="Voodoo-", suffix=".txt", delete=False) as scratch:
                    document = Path(scratch.name)
                print(f"Use only {document.name}. Changing tabs ends the demo.")
                subprocess.Popen(["notepad.exe", str(document)])
                editor = connect_editor(cli, tab, document)
                print("Type wire, dust, heart, voodoo or home on the last line.")
                print("Or replace the whole document with draw and seven rows of seven . or # characters.")
            print(f"Press Enter here to undo. The demo ends automatically in {seconds}s.", flush=True)
            deadline = time.monotonic() + seconds
            check = 0
            while time.monotonic() < deadline:
                time.sleep(.1)
                if sys.stdin.isatty() and msvcrt.kbhit() and msvcrt.getwch() == "\r":
                    break
                if notepad and find_editor(document) != editor:
                    print("Notepad selection changed. Stopping.")
                    break
                if check % 10 == 0 and not has_example():
                    break
                check += 1
        finally:
            try:
                cli("undo", "--mod", "scene-director", "--app", "chrome", "--isolated")
            except subprocess.CalledProcessError:
                if has_example():
                    raise
                print("The example tab is already closed.")
        if has_example():
            print("Mod removed. The original scene will stay open for three seconds.", flush=True)
            time.sleep(3)
    finally:
        if has_example():
            try:
                with local.open(api + "close/" + tab, timeout=3) as response:
                    response.read()
            except OSError:
                if has_example():
                    raise
        if not wait_for_chrome(browser["pid"]):
            print("Chrome is still using the temporary profile. Close the demo browser when finished.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--notepad", action="store_true", help="listen to a new scratch document on Windows")
    parser.add_argument("--offline", action="store_true", help="require a populated Three.js cache")
    parser.add_argument("--prepare", action="store_true", help="verify the example files and exit")
    parser.add_argument("--cache", type=Path,
                        default=Path(os.getenv("LOCALAPPDATA", Path.home() / ".cache")) / "Voodoo" / "three-r187")
    parser.add_argument("--seconds", type=int, default=180, help="duration in seconds, from 1 to 3600")
    args = parser.parse_args()
    if not 1 <= args.seconds <= 3600:
        parser.error("--seconds must be between 1 and 3600")
    if sys.platform != "win32" and not args.prepare:
        parser.error("This launcher requires Windows.")
    print("Littlest Tokyo by Glen Fox (CC BY 4.0), Three.js r187. See docs/media/README.md.")
    assets = fetch(args.cache.resolve(), args.offline)
    if args.prepare:
        print(f"Verified {len(assets)} files in {args.cache}")
        return
    with tempfile.TemporaryDirectory(prefix="voodoo-scene-", ignore_cleanup_errors=True) as tmp:
        profile = Path(tmp)
        exe = profile / "voodoo.exe"
        subprocess.run(["go", "build", "-mod=readonly", "-o", exe, "./cmd/voodoo"], cwd=ROOT, check=True)
        env = {k: v for k, v in os.environ.items() if not k.startswith("VOODOO_")}
        for key in ("APPDATA", "LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME"):
            env[key] = tmp

        def cli(*args):
            command = list(args)
            command.insert(command.index("--") if "--" in command else len(command), "--json")
            result = subprocess.run([exe, *command], cwd=profile, env=env, stdout=subprocess.PIPE,
                                    creationflags=subprocess.CREATE_NO_WINDOW, timeout=45, check=True)
            return json.loads(result.stdout) if result.stdout else None

        with serve(assets | mod_assets()) as (url, ready):
            try:
                run_demo(cli, profile, url, ready, args.notepad, args.seconds)
            finally:
                cli("sidecar", "stop")


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        print("Demo interrupted.")
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
