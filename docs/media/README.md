# Voodoo · Mod anything

The original Windows recordings are silent. Open [the demo page](../index.html) offline in a browser that supports H.264 and AAC. Playback needs no app connection.

## Rift

The [animated excerpt](rift.webp) shows an isolated Blender 4.5.18 LTS window on Windows. A scripted run used the Voodoo CLI to drive the live modifier and viewport material colors. The excerpt crops the window, shortens waits, adds command captions and opens on the merged result. The [city generator](../../examples/drivers/blender/city.py) creates one editable mesh with 562 buildings. No third-party city model is needed.

The [driver](../../examples/drivers/blender/) uses Blender’s Python API. The [Go branch engine](../../internal/branch/branch.go) stores the selected property values and checks for conflicts. The browser experiment uses that same Go code with two local properties and a WebGL renderer. It has no access to Blender.

## Gravity

The animated excerpt is a capture of Chrome, VS Code and the mod’s temporary Windows layer, positioned using their recorded screen coordinates. It shortens waits and adds a pointer, application names and a save cue. Automated input selected the image and typed the signature in a disposable editor. The WAV was generated from the saved text. The browser uses a Fourier transform to display the result. The effect is a sonification of a photograph.

The Moon image is [Clementine PIA00302, NASA/JPL](https://images.nasa.gov/details/PIA00302). The second text sample uses [Apollo 17 AS17-148-22727, NASA/JSC](https://images.nasa.gov/details/as17-148-22727). Both samples were reduced to a monochrome grid and signed in VS Code. Neither agency endorses this project.

## Scene Director

The README excerpt and the four scene stills show the unmodified Three.js r187 keyframes example running locally with the Scene Director mod. Automated edits in one Notepad scratch document drove the scene through Voodoo. The excerpt places cropped captures of the edit control beside the WebGL canvas and shortens the waits. The mod sampled 60,000 points from the city. Editing the drawing changed the target cells without reloading the page. The offline drawing editor prepares the same text format locally.

## What you see

| Original recording | What happens on screen | What the current launcher does |
| --- | --- | --- |
| [Three.js / WebGL](clips/01-webgl.mp4) | A rotating city switches between its original appearance, X-ray, CRT and a wireframe. | Opens a local WebGL scene in an isolated Chrome profile. The same four view modes are available. |
| [Window Portal](clips/02-window-portal.mp4) | A running radar remains visible in the corner of Windows Terminal. The preview follows the host. Removing the mod detaches it. | Docks a live Windows DWM thumbnail. The preview is read-only. The launcher can create two windows or let you pick your own. |
| [VS Code](clips/03-vscode.mp4) | Peer cursors and edits cross between two workbenches. | Uses a local relay and two temporary scratchpads with extensions disabled. Changes stay out of project files. |
| [Notepad and Chrome](clips/04-notepad-chrome.mp4) | In a designated Notepad document, commands change the speed, gravity and sky of the Chrome runner. | Routes recognized commands to the isolated Chrome session. The `night` command toggles the sky in either direction. |

## Video Shelf

[Watch in English](shelf.mp4) · [Xem bằng tiếng Việt](shelf-vi.mp4) · [English captions](shelf.en.vtt) · [Phụ đề tiếng Việt](shelf.vi.vtt)

This 21-second cut uses a recording of an isolated Chrome tab on Windows. The only files in the directory served by Python were the four MP4s above. The mod adds controls to the rendered document. Switching clips pauses the first one. Undo leaves the same list element connected. Browser automation drove playback during capture. The video crops and retimes the capture and shows command excerpts and the successful requests from that run. Chrome also requested a missing favicon. See the full commands under **Mod the demo folder** on [the demo page](../index.html#try-video-shelf).

| Time | English | Tiếng Việt |
| --- | --- | --- |
| 00:00 | Four videos. No index.html. | Thư mục này chỉ có bốn video. |
| 00:03 | This is Python’s built-in file server. Apply one Voodoo mod. | Đây là trang liệt kê tệp có sẵn của Python. Bật một bản mod của Voodoo. |
| 00:07 | Now those links are video players. Start another one. The first one pauses. | Bốn đường dẫn thành bốn trình phát. Mở video kế bên, cái đầu tự dừng. |
| 00:12 | Undo. Same tab. The original links are back. | Gỡ bản mod. Vẫn tab đó, bốn đường dẫn đã trở lại. |
| 00:15 | Check the log. One request for the page. No reload. | Nhìn nhật ký mà xem. Trình duyệt chỉ tải trang đúng một lần. |
| 00:19 | What would you mod? | Bạn muốn mod ứng dụng nào? |

## Credits

- Voodoo and the source recordings by datphalm. The cuts include an original score and sound effects. English narration uses [Kokoro](https://huggingface.co/hexgrad/Kokoro-82M) with the `af_heart` voice. Vietnamese narration uses [VieNeu-TTS](https://huggingface.co/pnnbao-ump/VieNeu-TTS-v3-Turbo) with the Hải Đăng voice. Both voices are synthetic.
- [Littlest Tokyo](https://sketchfab.com/models/94b24a60dc1b48248de50bf087c0f042) by Glen Fox (glenatron) appears in the [Three.js keyframes example](https://threejs.org/examples/webgl_animation_keyframes.html) under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Changes include live shading, particle sampling and rearrangement, cropping, timing and labels. Keep this attribution and the license link when sharing.
- Motion graphics use Be Vietnam Pro and IBM Plex Mono. The project’s MIT license covers Voodoo code. Third-party artwork, application interfaces and trademarks remain subject to their respective rights.
