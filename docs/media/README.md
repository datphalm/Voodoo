# Voodoo · Mod anything

[Watch in English](voodoo.mp4) · [Xem bằng tiếng Việt](voodoo-vi.mp4) · [English captions](voodoo.en.vtt) · [Phụ đề tiếng Việt](voodoo.vi.vtt)

The 52-second cuts have narration and open captions. The original Windows recordings below are silent. To watch offline, open [the demo page](../index.html) in a browser that plays H.264 and AAC. No app connection is needed for playback.

## What you see

| Original recording | What happens on screen | What the current launcher does |
| --- | --- | --- |
| [Three.js / WebGL](clips/01-webgl.mp4) | A rotating city switches between its original appearance, X-ray, CRT and a wireframe. | Opens a local WebGL scene in an isolated Chrome profile. The same four view modes are available. |
| [Window Portal](clips/02-window-portal.mp4) | A running radar remains visible in the corner of Windows Terminal. The preview follows the host. Removing the mod detaches it. | Docks a live Windows DWM thumbnail. The preview is read-only. The launcher can create two windows or let you pick your own. |
| [VS Code](clips/03-vscode.mp4) | Peer cursors and edits cross between two workbenches. | Uses a local relay and two temporary scratchpads with extensions disabled. Changes stay out of project files. |
| [Notepad and Chrome](clips/04-notepad-chrome.mp4) | In a designated Notepad document, commands change the speed, gravity and sky of the Chrome runner. | Routes recognized commands to the isolated Chrome session. The `night` command toggles the sky in either direction. |

The narrated cuts reframe and retime these recordings. From 00:29 to 00:48 a diagram illustrates a local run of `examples/quickstart/portable.py`. Python and Go each expose an in-memory lamp with the same writable property. The example records a write, disconnects Python, compiles the replay hint and checks the lock. Live verification writes to the Go driver, reads the result and rolls the edit back. Its final power is off at revision 2. The diagram shows an excerpt of the generated rule. Replaying other actions requires a compatible target and a supported replay hint.

## Transcript

| Time | English | Tiếng Việt |
| --- | --- | --- |
| 00:00 | That X-ray button? The website never shipped it. | Trang web này vốn không có nút X-ray. |
| 00:02 | Voodoo adds it while the scene is still running. Watch the wireframe. | Voodoo thêm nó ngay khi mô hình đang xoay. Nhìn phần khung lưới này. |
| 00:06 | Pin a live window to Windows Terminal. Now drag it. | Còn đây là hình ảnh trực tiếp từ một cửa sổ khác, ghim vào góc Terminal. |
| 00:11 | Remove the mod. Only the preview disappears. | Kéo đi đâu, nó theo tới đó. Gỡ bản mod, chỉ khung hình biến mất. |
| 00:14 | Two VS Code windows. Watch both cursors move. Zero extensions. | Hai cửa sổ VS Code, hai con trỏ cùng gõ. Chẳng cần cài thêm tiện ích nào. |
| 00:19 | Type one word in Notepad. Chrome switches from night to day. | Gõ một chữ trong Notepad. Ở cửa sổ bên kia, trời sáng lên rồi. |
| 00:23 | Four mods. One local runtime. Change what an app can do without editing its source. | Cả bốn đều dùng Voodoo. Bạn có thể thêm tính năng vào ứng dụng đang chạy mà không cần sửa mã nguồn của nó. |
| 00:29 | Here's the fun part. Switch on a lamp with a Python driver. Record the write, then disconnect. | Đây mới là phần mình thích nhất. Ghi lại một lần bật đèn bằng Python, rồi ngắt hẳn kết nối. |
| 00:35 | Compile that action into a mod. You can read the whole rule. | Voodoo biến thao tác vừa rồi thành một bản mod. Đây là mã thật. |
| 00:39 | Replay it on a Go driver with the same interface. | Giờ chạy lại bản mod ấy trên một driver viết bằng ngôn ngữ Go. |
| 00:42 | The lamp is off again. Revision two proves it changed twice. No model calls. | Đèn đã tắt. Để ý số hai nhé. Một lần bật, và một lần hoàn tác. |
| 00:48 | Which two apps would you connect? | Nếu là bạn, bạn sẽ kết nối hai ứng dụng nào? |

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
- [Littlest Tokyo](https://sketchfab.com/models/94b24a60dc1b48248de50bf087c0f042) by Glen Fox (glenatron) appears in the [Three.js keyframes example](https://threejs.org/examples/webgl_animation_keyframes.html) under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Changes include live shading, cropping, timing, labels and narration. Keep this attribution and the license link when sharing.
- Motion graphics use Be Vietnam Pro and IBM Plex Mono. The project’s MIT license covers Voodoo code. Third-party artwork, application interfaces and trademarks remain subject to their respective rights.
