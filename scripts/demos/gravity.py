"""Open one JPEG/PNG in Chrome, drop it into VS Code, then hear the saved text."""

import argparse
from contextlib import contextmanager
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import queue
import re
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request

import gravity_audio as audio
from scene_director import ROOT, select_tab

MOD = ROOT / "mods" / "gravity"
NASA = {
    "moon": ("PIA00302", "caf0c06f9a5d2b5c6b0f16eb8e090412072d778a343c06cbb419e73a1599357d"),
    "earth": ("as17-148-22727", "a68408d781f529434e210cf261c43fb529754659e300bbc9385a71441ecc0a83"),
}
LIMIT = 12 * 1024 * 1024


def image_bytes(image, name, cache, offline):
    if image is not None:
        with image.open("rb") as source:
            data = source.read(LIMIT + 1)
    else:
        key, digest = NASA[name]
        path = cache / (name + ".jpg")
        if path.exists():
            with path.open("rb") as source:
                data = source.read(LIMIT + 1)
        elif offline:
            raise ValueError(f"{path} is missing. Run --prepare or supply --image.")
        else:
            url = f"https://images-assets.nasa.gov/image/{key}/{key}~medium.jpg"
            with urllib.request.urlopen(url, timeout=30) as response:
                data = response.read(LIMIT + 1)
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError(f"Unexpected bytes for {key}. Check the cache or use --image.")
        if not path.exists():
            cache.mkdir(exist_ok=True, parents=True)
            with path.open("xb") as dest:
                dest.write(data)
    if len(data) <= LIMIT:
        if data.startswith(b"\xff\xd8\xff"):
            return "jpg", data
        if data.startswith(b"\x89PNG\r\n\x1a\n"):
            return "png", data
    raise ValueError("Choose a JPEG or PNG up to 12 MiB.")


def box(rect):
    if (not isinstance(rect, list) or len(rect) != 4
            or not all(type(v) in (int, float) and -65536 < v < 65536 for v in rect)
            or not all(1 <= v <= 16384 for v in rect[2:])):
        raise ValueError("Unexpected window geometry")
    return rect


def check_transfer(obj):
    if not isinstance(obj, dict) or type(obj.get("reduced")) is not bool:
        raise ValueError("Expected a transfer")
    box(obj.get("source"))
    grid = obj.get("values")
    if not isinstance(grid, str) or not re.fullmatch("[a-f0-9]{3024}", grid):
        raise ValueError("Unexpected brightness matrix")
    return obj


def convert(cli, grid):
    """Write only the mod's scratch cells in the isolated, pinned workbench."""
    scope = ("--app", "code", "--isolated", "--tab", "workbench.html")

    def cells(name, count):
        nodes = cli("graph", "query", ".gravity-" + name, *scope) or []
        nodes.sort(key=lambda n: n["attributes"]["id"])
        if len(nodes) != count or any(n["attributes"]["id"] != f"gravity-{name}-{i}"
                                     for i, n in enumerate(nodes)):
            raise RuntimeError("Unexpected Gravity graph cells")
        return nodes

    for i, n in enumerate(cells("in", 4)):
        cli("graph", "write", n["id"], "text", "--value", json.dumps(grid[i*756:(i+1)*756]),
            "--expected", str(n["revision"]), *scope)
    output = [next(c["value"] for c in n["cells"] if c["name"] == "text") for n in cells("out", 5)]
    if "waiting" in output:
        raise ValueError("Keep the blank Gravity.txt tab active before clicking the photo.")
    lines = [s for group in output[:4] for s in json.loads(group)]
    if (len(lines) != audio.HEIGHT or any(not isinstance(s, str) or len(s) > audio.WIDTH
            or any(c not in audio.RAMP for c in s) for s in lines)):
        raise ValueError("Unexpected sheet")
    return lines, box(json.loads(output[4]))


class Exchange:
    def __init__(self):
        self.transfer = queue.Queue(maxsize=1)
        self.signal = (0, b"")
        self.go = threading.Event()

    def publish(self, data):
        self.signal = (self.signal[0] + 1, data)


@contextmanager
def serve(kind, image, exchange, motion=False):
    module = (MOD / "spectrum.js").read_bytes()
    lock = json.loads((MOD / "voodoo.lock").read_text(encoding="utf-8"))
    if hashlib.sha256(module).hexdigest() != lock["files"]["spectrum.js"]:
        raise ValueError("spectrum.js does not match the Gravity lock")
    photo = "/gravity/source." + kind + ("?motion=on" if motion else "")
    accepted = threading.Event()
    guard = threading.Lock()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def reply(self, mime, data, revision=0):
            self.send_response(200 if data else 204)
            self.send_header("Cache-Control", "no-store")
            self.send_header("X-Content-Type-Options", "nosniff")
            self.send_header("Cross-Origin-Resource-Policy", "same-origin")
            self.send_header("X-Revision", str(revision))
            if data:
                self.send_header("Content-Type", mime)
                self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            if data:
                self.wfile.write(data)

        def do_GET(self):
            if self.headers.get("Host") != address:
                return self.send_error(404)
            if self.path == "/favicon.ico":
                return self.reply("image/x-icon", b"")
            if self.path == photo:
                return self.reply("image/jpeg" if kind == "jpg" else "image/png", image)
            if self.path == "/gravity/spectrum.js":
                return self.reply("text/javascript", module)
            prefix = "/gravity/signal.wav?after="
            rev = self.path.removeprefix(prefix)
            if self.path.startswith(prefix) and len(rev) <= 10 and rev.isdecimal():
                number, wav = exchange.signal
                return self.reply("audio/wav", wav if number > int(rev) else b"", number)
            self.send_error(404)

        def do_POST(self):
            if (self.path != "/gravity/transfer" or self.headers.get("Host") != address
                    or self.headers.get("Origin") != origin or self.headers.get("Content-Type") != "application/json"):
                return self.send_error(403)
            try:
                length = int(self.headers.get("Content-Length", 0))
                if not 1 <= length <= 8192:
                    raise ValueError()
                self.connection.settimeout(2)
                obj = check_transfer(json.loads(self.rfile.read(length)))
            except (ValueError, RecursionError, OSError):
                return self.send_error(400)
            with guard:
                if accepted.is_set():
                    return self.send_error(409)
                accepted.set()
                exchange.transfer.put_nowait(obj)
            if not exchange.go.wait(12):
                return self.send_error(504)
            self.reply("text/plain", b"ok")

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        address = f"127.0.0.1:{server.server_port}"
        origin = "http://" + address
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            yield origin, origin + photo
        finally:
            server.shutdown()
            worker.join()


def settings(profile, scale):
    prefs = {
        "telemetry.telemetryLevel": "off", "update.mode": "none", "extensions.autoUpdate": False,
        "extensions.autoCheckUpdates": False, "workbench.startupEditor": "none", "window.restoreWindows": "none",
        "chat.disableAIFeatures": True, "editor.fontFamily": "Consolas", "editor.fontSize": 16,
        "editor.lineHeight": 20, "editor.minimap.enabled": False, "editor.wordWrap": "off",
        "editor.renderWhitespace": "none", "editor.scrollBeyondLastLine": False, "editor.folding": False,
        "editor.glyphMargin": False, "editor.guides.indentation": False, "editor.lineNumbersMinChars": 2, "editor.lineDecorationsWidth": 8,
        "editor.padding.top": 12, "workbench.colorTheme": "Default Dark Modern", "window.zoomLevel": scale,
        "workbench.colorCustomizations": {"editor.background": "#090f1c", "editor.foreground": "#a6f7e4"},
        "window.commandCenter": False, "breadcrumbs.enabled": False, "workbench.tips.enabled": False,
    }
    directory = profile / "voodoo" / "profiles" / "code" / "User"
    directory.mkdir(exist_ok=True, parents=True)
    (directory / "settings.json").write_text(json.dumps(prefs), encoding="utf-8")


def make_cli(profile, exe):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("VOODOO_", "VSCODE_", "ELECTRON_"))}
    for key in ("APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "TEMP", "TMP"):
        env[key] = str(profile)
    home = profile / "home"
    (home / ".vscode").mkdir(parents=True)
    (home / ".copilot").mkdir()
    env.update(HOME=str(home), USERPROFILE=str(home), COPILOT_HOME=str(home / ".copilot"))

    def cli(*args):
        command = list(args)
        command.insert(command.index("--") if "--" in command else len(command), "--json")
        session_env = env.copy()
        if args[:2] == ("attach", "chrome"):
            for key in ("USERPROFILE", "TEMP", "TMP"):
                session_env[key] = os.environ[key]
        result = subprocess.run([exe, *command], cwd=profile, env=session_env, stdout=subprocess.PIPE,
                                creationflags=subprocess.CREATE_NO_WINDOW, timeout=45, check=True)
        return json.loads(result.stdout) if result.stdout else None

    return cli


def code_path():
    for directory in (os.environ.get("LOCALAPPDATA", "") + "/Programs", os.environ.get("ProgramFiles", "")):
        path = Path(directory) / "Microsoft VS Code" / "Code.exe"
        if path.is_file() and not (path.parent / "data").exists():
            return path.resolve()
    raise ValueError("Install a standard non-portable build of VS Code desktop.")


def port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return str(listener.getsockname()[1])


@contextmanager
def pair(cli, profile, url, document, code):
    import gravity_windows as desktop
    from contextlib import ExitStack
    with ExitStack() as cleanup:
        cli("verify", MOD)
        chrome = cli("attach", "chrome", "--isolated", "--port", port(), "--timeout", "30s", "--url", url, "--",
                     "--no-first-run", "--no-default-browser-check", "--disable-background-mode")
        tab = select_tab(chrome, url, profile)
        cleanup.callback(desktop.close_tab, chrome, tab, url)
        settings(profile, desktop.zoom())
        editor = cli("attach", code, "--isolated", "--port", port(), "--timeout", "30s", "--",
                     "--disable-extensions", "--disable-telemetry", "--new-window", "--disable-updates",
                     "--disable-experiments", "--skip-welcome", "--skip-release-notes",
                     f"--extensions-dir={profile / 'extensions'}", f"--shared-data-dir={profile / 'shared'}",
                     f"--agent-plugins-dir={profile / 'plugins'}", f"--agents-user-data-dir={profile / 'agents'}",
                     f"--agents-extensions-dir={profile / 'agent-extensions'}", document)
        if (editor["appId"] != "code" or not editor["isolated"] or editor.get("reused")
                or Path(editor["userDataDir"]).resolve() != (profile / "voodoo/profiles/code").resolve()):
            raise RuntimeError("Expected a fresh isolated workbench")
        hwnd = desktop.find(editor["pid"])
        cleanup.callback(desktop.close_code, hwnd, editor["pid"])
        handles = desktop.arrange(desktop.find(chrome["pid"]), hwnd)
        for app, name, target, session in (("code", code, "workbench.html", editor), ("chrome", "chrome", tab, chrome)):
            applied = cli("apply", MOD, name, "--isolated", "--lock", "--port", str(session["port"]), "--tab", target)
            cleanup.callback(cli, "undo", "--mod", "gravity", "--app", app, "--isolated")
            actual, = applied["targets"]
            if actual.get("pid") != session["pid"] or len(actual.get("pages", [])) != 1:
                raise RuntimeError(f"Unexpected {app} target")
            if app == "code":
                for _ in range(55):
                    nodes = cli("graph", "query", "#gravity-workbench", "--app", "code", "--isolated", "--tab", target)
                    if len(nodes or []) == 1 and nodes[0]["name"] == "ready":
                        break
                    time.sleep(.16)
                else:
                    raise RuntimeError("The disposable editor did not finish opening Gravity.txt")
        yield handles, chrome, editor


def watch(document, exchange, handles, seconds, cli):
    import gravity_windows as desktop
    import msvcrt
    print("Click the photo in Chrome. Type a caption on line 1 in VS Code, then Ctrl+S.", flush=True)
    print(f"Press Enter here to undo, or wait {seconds}s. Files stay in {document.parent}", flush=True)
    until = time.monotonic() + seconds
    previous = None
    while time.monotonic() < until and desktop.active(handles):
        if sys.stdin.isatty() and msvcrt.kbhit() and msvcrt.getwch() == "\r":
            break
        if previous is None:
            try:
                data = exchange.transfer.get(timeout=.1)
            except queue.Empty:
                continue
            data["lines"], data["target"] = convert(cli, data["values"])
            previous = ("\n" + "\n".join(data["lines"]) + "\n").encode("ascii")

            def land():
                if document.is_symlink() or not document.is_file():
                    raise ValueError("The scratch file was moved")
                with document.open("r+b") as f:
                    if f.read(2) != b"\n":
                        raise ValueError("The scratch file has changed")
                    f.seek(0)
                    f.write(previous)
                print("Photo landed. Edit line 1 and save to generate a WAV file.", flush=True)

            desktop.fly(data, handles, exchange.go.set, land)
        else:
            time.sleep(.12)
            if document.is_symlink() or not document.is_file():
                break
            with document.open("rb") as f:
                saved = f.read(8193)
            if saved == previous:
                continue
            previous = saved
            try:
                text = saved.decode("ascii")
                wav = audio.synthesize(text)
            except ValueError as e:
                print("Check the saved sheet:", e, flush=True)
                continue
            path = document.with_name(f"Gravity-{exchange.signal[0] + 1:02d}.wav")
            with path.open("xb") as f:
                f.write(wav)
            exchange.publish(wav)
            print(f"Playing {path}. Click the Chrome tab's image to replay, Esc to restore.", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    source = parser.add_mutually_exclusive_group()
    source.add_argument("--sample", choices=sorted(NASA), default="moon")
    source.add_argument("--image", type=Path, help="a local JPEG or PNG you have permission to use")
    parser.add_argument("--offline", action="store_true", help="skip sample downloads")
    parser.add_argument("--prepare", action="store_true", help="verify the photo and exit")
    parser.add_argument("--motion", action="store_true", help="animate even with reduced motion enabled")
    parser.add_argument("--seconds", type=int, default=180)
    parser.add_argument("--cache", type=Path,
                        default=Path(os.getenv("LOCALAPPDATA", Path.home() / ".cache")) / "Voodoo" / "gravity")
    args = parser.parse_args()
    if not 1 <= args.seconds <= 3600:
        parser.error("--seconds must be between 1 and 3600")
    if sys.platform != "win32" and not args.prepare:
        parser.error("The interactive demo needs Windows.")
    kind, image = image_bytes(args.image, args.sample, args.cache, args.offline)
    if args.prepare:
        print(f"Verified {kind} ({len(image)} bytes)")
        return
    code = code_path()
    exchange = Exchange()
    with tempfile.TemporaryDirectory(prefix="voodoo-gravity-", ignore_cleanup_errors=True) as tmp:
        profile = Path(tmp)
        exe = profile / "voodoo.exe"
        subprocess.run(["go", "build", "-mod=readonly", "-o", exe, "./cmd/voodoo"], cwd=ROOT, check=True)
        document = Path(tempfile.mkdtemp(prefix="Voodoo-Sound-")) / "Gravity.txt"
        document.write_bytes(b"\n")
        with serve(kind, image, exchange, args.motion) as (_, url):
            cli = make_cli(profile, exe)
            try:
                with pair(cli, profile, url, document, code) as (handles, _, _):
                    watch(document, exchange, handles, args.seconds, cli)
            finally:
                cli("sidecar", "stop")


if __name__ == "__main__":
    main()
