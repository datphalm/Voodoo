<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/voodoo-logo-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/voodoo-logo-light.svg" />
  <img src="docs/assets/voodoo-logo-light.svg" alt="voodoo" width="340" />
</picture>

<br />

**Phần mềm mã nguồn đóng cũng có thể thay đổi ngay khi đang chạy.**

**Mod anything.** Phân nhánh trạng thái khi ứng dụng đang chạy. Thay shader giữa hai khung hình. Thêm chế độ cộng tác vào trình soạn thảo. Biến một thao tác thành quy tắc chạy ngay trên máy.

[![CI](https://img.shields.io/badge/CI-win_%C2%B7_linux_%C2%B7_macos-22C55E?style=flat-square&logo=githubactions&logoColor=white)](.github/workflows/ci.yml)
[![CLI and MCP 2.0.0](https://img.shields.io/badge/CLI_%26_MCP-2.0.0-0EA5E9?style=flat-square)](CHANGELOG.md)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![VDP v1](https://img.shields.io/badge/VDP-v1-475569?style=flat-square)](docs/VDP_V1_SPEC.md)
[![30 MCP tools](https://img.shields.io/badge/MCP-30_tools-334155?style=flat-square)](mcp.json)

[Trình diễn](#trình-diễn) · [Chạy thử](#chạy-thử-trong-60-giây) · [17 mod](mods/) · [Viết driver](docs/WRITING_A_DRIVER.md) · [Hiệu năng](docs/BENCHMARKS.md) · <a href="README.md">English</a>

<br />

<a href="docs/LOCAL_DEMOS.md#rift"><img src="docs/media/rift.webp" alt="Trong cùng một cửa sổ Blender, Voodoo gộp góc uốn 360° với màu đêm. Khi hai nhánh sửa cùng góc, cảnh vẫn ở −180°." width="960" /></a>

<sub><b>Một thành phố, hai nhánh.</b> Một nhánh cuộn 562 tòa nhà thành vành đai. Nhánh kia bật đèn đêm. <code>voodoo branch merge orbit</code> gộp cả hai ngay trong Blender. <a href="docs/LOCAL_DEMOS.md#rift">Thử Rift</a> · <a href="docs/media/README.md#rift">Cách quay</a></sub>

</div>

Voodoo cho phép bạn thay đổi hành vi của phần mềm ngay khi nó đang chạy. Mỗi driver cho biết những gì bạn có thể đọc, sửa và theo dõi. CLI, Studio và trợ lý lập trình cùng dùng một đồ thị trạng thái trên máy. Bạn có thể thử nhiều hướng, xem phần khác biệt rồi gộp các thay đổi tương thích.

**Thử phân nhánh trong Blender.** Từ thư mục gốc dự án, chạy lệnh sau với Blender 4.5 LTS, Python 3.10+ và Go 1.27.

```sh
python -B scripts/demos/rift.py
```

Khi thành phố cuộn thành vòng, gõ `checkout night` rồi `checkout orbit` trong terminal. Gõ `checkout fusion` để quay lại bản gộp. Thêm `--selection` khi khởi chạy để [gộp hai chỉnh sửa trên khối lập phương mặc định hoặc thử với mô hình của bạn](examples/drivers/blender/).

[Thử Rift khi chưa cài Blender](examples/rift/). Dùng Go và Python để tạo một tệp HTML chạy ngoại tuyến. Kéo đường chia giữa hai nhánh, bay dọc sông hoặc nhập mô hình OBJ của bạn rồi xuất ra PLY.

<details>
<summary>Giấu một bức ảnh và chữ ký trong âm thanh</summary>

<p align="center">
<a href="docs/LOCAL_DEMOS.md#gravity"><img src="docs/media/gravity.webp" alt="Ảnh Mặt Trăng từ Chrome biến thành ký tự trong VS Code. Lưu văn bản và chữ ký VOODOO để thấy cả hai trong phổ âm thanh." width="880" /></a>

<sub><b>Chrome → VS Code → WAV.</b> Mở riêng tệp âm thanh bằng FFmpeg. Bạn vẫn thấy Mặt Trăng và dòng chữ vừa gõ. <a href="docs/LOCAL_DEMOS.md#gravity">Thử Gravity</a> · <a href="docs/media/README.md#gravity">Nguồn ảnh và cách quay</a></sub>
</p>

**Thử với ảnh của bạn.** Trên Windows, cần Chrome, VS Code, Python 3.10+ và Go 1.27. Chạy từ thư mục gốc của dự án. Lần đầu, chương trình tải một ảnh NASA và mở hai cửa sổ riêng để thử.

```powershell
python -B scripts/demos/gravity.py
```

Bấm vào ảnh rồi nhấn vào vùng soạn thảo trong VS Code. Nhấn Ctrl+Home, gõ tên không dấu ở dòng đầu và lưu bằng Ctrl+S. Đổi tên rồi lưu lần nữa. [Dùng ảnh riêng hoặc kiểm tra WAV bằng FFmpeg](docs/LOCAL_DEMOS.md#gravity). Bạn cũng có thể mở [docs/gravity.html](docs/gravity.html) trên máy để thử riêng phần âm thanh.

</details>

<details>
<summary>Xem cách điều khiển thành phố 3D bằng một hình vẽ</summary>

<p align="center">
<a href="docs/LOCAL_DEMOS.md#scene-director"><img src="docs/media/scene-director.webp" alt="Trong cùng một tab, 60.000 điểm lấy từ mô hình thành phố chuyển thành hình vẽ trong Notepad. Sửa vài dấu thăng để khuôn mặt cười và nháy mắt." width="880" /></a>

<sub><b>Notepad → Chrome.</b> Vẽ bằng <code>#</code> và <code>.</code> Voodoo xếp 60.000 điểm lấy từ bề mặt thành phố theo hình bạn vẽ. <a href="docs/media/README.md#credits">Littlest Tokyo của Glen Fox · CC BY 4.0</a></sub>
</p>

Thử [Scene Director](mods/scene-director/mod.js) trên Windows với Chrome, WebGL 2, Go 1.27 và Python 3.10+. Lần đầu, lệnh này tải khoảng 7 MB từ Three.js r187, kiểm tra mã băm rồi mở ví dụ gốc trong hồ sơ Chrome riêng.

```powershell
python -B scripts/demos/scene_director.py --notepad
```

Trong tài liệu Notepad mới, gõ lần lượt `wire`, `dust` và `heart` trên các dòng riêng. Sau đó thay toàn bộ nội dung bằng [một hình 7 × 7](docs/LOCAL_DEMOS.md#scene-director). Đổi chỗ dòng thứ 5 và thứ 7 của hình để biến mặt buồn thành mặt cười. Nhấn Enter trong terminal để gỡ mod.

</details>

## Trình diễn

Bốn bản quay gốc đều không có âm thanh. Bấm vào từng hình để phát qua jsDelivr hoặc [mở tệp trên GitHub](docs/media/README.md#what-you-see). Chạy các lệnh sau từ thư mục gốc của dự án bằng PowerShell 5.1+ với Go 1.27 hoặc `voodoo.exe`. Chỉ dùng cửa sổ thử nghiệm bạn được phép thay đổi.

### Ghim một cửa sổ đang chạy vào Windows Terminal

<p align="center">
  <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/02-window-portal.mp4"><img src="docs/media/window-portal.webp" alt="Cùng một vệt quét xuất hiện trên cửa sổ radar và trong góc Terminal khi di chuyển." width="820" /></a>
</p>

Bảng radar nằm ở một cửa sổ riêng. Kéo Terminal, hình thu nhỏ trực tiếp đi theo. Khi gỡ mod, hình thu nhỏ DWM biến mất và cửa sổ radar vẫn chạy.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/02-window-portal.mp4">Xem bản gốc</a> · <a href="mods/window-portal/">Mã nguồn mod</a> · <a href="docs/LOCAL_DEMOS.md#2-dock-a-live-window">Cách chạy và gỡ</a>

```powershell
powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1
```

Bản thử tự tạo hai cửa sổ và gỡ hình sau 15 giây. Để tự chọn hai cửa sổ, dùng lệnh sau.

```powershell
powershell -STA -NoProfile -File .\scripts\demos\demo-window-portal.ps1 -Pick -Seconds 120
```

### Thay hiệu ứng WebGL2 trong lúc Three.js đang chạy

<p align="center">
  <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/01-webgl.mp4"><img src="docs/media/webgl.webp" alt="Thành phố đang xoay lần lượt hiện hiệu ứng X-ray, CRT và khung lưới." width="820" /></a>
</p>

Nhìn xuyên qua các tòa nhà, chuyển sang màn hình CRT rồi hiện khung lưới. Bản quay dùng Littlest Tokyo. Lệnh bên dưới mở một cảnh nhỏ trên máy để bạn thử cả bốn chế độ ngoại tuyến.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/01-webgl.mp4">Xem bản gốc</a> · <a href="mods/canvas-xray-shader/">Mã nguồn mod</a> · <a href="docs/LOCAL_DEMOS.md#3-switch-webgl-passes">Cách chạy và gỡ</a>

```powershell
powershell -NoProfile -File .\scripts\demos\demo-shader-xray.ps1
```

### Kết nối hai cửa sổ VS Code để cùng sửa mã

<p align="center">
  <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/03-vscode.mp4"><img src="docs/media/vscode.webp" alt="Hai con trỏ di chuyển và cả hai cửa sổ VS Code cùng nhận nội dung mới." width="820" /></a>
</p>

Hai cửa sổ VS Code đều tắt tiện ích mở rộng. Một relay cục bộ chuyển nội dung vừa sửa và vị trí con trỏ theo cả hai chiều. Hãy chép lại phần bạn muốn giữ trước khi hai vùng soạn thảo tạm đóng sau hai phút.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/03-vscode.mp4">Xem bản gốc</a> · <a href="mods/vscode-live-coop/">Mã nguồn mod</a> · <a href="docs/LOCAL_DEMOS.md#4-pair-in-vs-code-without-extensions">Cách chạy và gỡ</a>

```powershell
powershell -NoProfile -File .\scripts\demos\demo-vscode-coop.ps1
```

### Điều khiển Chrome từ Notepad

<p align="center">
  <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/04-notepad-chrome.mp4"><img src="docs/media/notepad-chrome.webp" alt="Khi tài liệu được chọn thay đổi, trò chạy trong Chrome đổi tốc độ và chuyển sang ban đêm." width="820" /></a>
</p>

Nhấn **Space** trong cửa sổ Chrome riêng. Gõ `night` ở dòng mới trong tài liệu Notepad được chọn. Bầu trời đổi màu khi con trỏ vẫn ở Notepad. Bạn cũng có thể thử `gravity 0.25` hoặc `speed 3x`.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/04-notepad-chrome.mp4">Xem bản gốc</a> · <a href="mods/dino-multiverse/">Mã nguồn mod</a> · <a href="docs/LOCAL_DEMOS.md#1-control-chrome-from-notepad">Cách chạy và gỡ</a>

```powershell
powershell -NoProfile -File .\scripts\demos\demo-dino.ps1 -ChromeDino
```

Gỡ riêng mod bằng `.\voodoo.exe undo --mod dino-multiverse --app chrome --isolated`.

## Chạy thử trong 60 giây

Từ thư mục gốc với Go 1.27, thử gửi cùng một sự kiện trước, trong và sau khi bật mod. Lần biên dịch đầu có thể cần tải [một mô-đun Go](go.mod).

```sh
go run ./cmd/voodoo demo
```

Một khung hình mất 24 ms chỉ kích hoạt cảnh báo khi quy tắc 16 ms đang bật. Bạn có thể [đổi ngưỡng hoặc xuất mod](docs/LOCAL_DEMOS.md#frame-alert).

Nếu có Python 3.10+, hãy [ghi một lần thay đổi trên driver Python rồi phát lại với driver Go](examples/quickstart/portable.py). Trên Windows, dùng `python` thay cho `python3`.

```sh
python3 -B examples/quickstart/portable.py
```

Dòng `power = false (revision 2)` cho biết đèn thử đã bật ở lần ghi thứ nhất rồi tắt khi hoàn tác. Hai driver cùng hỗ trợ một thuộc tính, nên quy tắc đã biên dịch có thể chạy trên máy mà không cần gọi mô hình AI.

Chưa có công cụ lập trình? Chọn **Code → Download ZIP**, giải nén và mở `docs/index.html` để xem các bản quay, duyệt mod hoặc thử viết quy tắc ngoại tuyến.

## Cách hoạt động

```mermaid
flowchart LR
  CLI <--> S["Sidecar · graph and event bus"]
  TUI["TUI · voodoo top"] <--> S
  Studio <--> S
  Agent["Coding agent"] <--> MCP["voodoo mcp"] <--> S
  S <--> VDP["VDP v1"] <--> Drivers["Driver processes"]
  S <--> Apps["Browser and desktop adapters"]
```

Đây là [quy tắc thật của Window Portal](mods/window-portal/mod.toml). Trình khởi chạy chọn hai cửa sổ. Quy tắc chỉ định vị trí và Windows vẽ hình thu nhỏ trực tiếp.

```toml
[rules.preview]
trigger = "apply"
action = "graft.attach"
args = '{"destination":{"left":8,"top":40,"right":344,"bottom":229},"fit":"cover","clientOnly":true,"opacity":255}'
```

Trong [Rift](scripts/demos/rift.py), [driver Blender](examples/drivers/blender/live.py) đọc góc uốn và màu vật liệu của một vật thể. [Lõi phân nhánh](internal/branch/branch.go) so sánh hai nhánh với tổ tiên chung. Nếu cả hai cùng đổi góc uốn sang hai giá trị khác nhau, Voodoo từ chối gộp trước khi ghi. Sau mỗi lần chuyển nhánh, [Voodoo đọc lại các thuộc tính](internal/diff/cells.go) để kiểm tra kết quả.

Cùng cơ chế chuyển sự kiện đó đưa [hình vẽ từ ô soạn thảo đã chọn](internal/session/commands.go) sang [mod Three.js](mods/scene-director/mod.js). Mod lấy mẫu từ các tam giác của cảnh rồi di chuyển điểm bằng GPU. Toàn bộ phần đọc lệnh và hiệu ứng nằm ngoài mã nguồn của trang gốc.

| Ví dụ | Điều cần quan sát |
| --- | --- |
| [Wish](examples/quickstart/wish.py) | Kiểm tra khóa và kết quả hoàn tác |
| [MCP](examples/quickstart/mcp.py) | Tìm driver đang kết nối qua `inspect_vdp` |
| [Trace, diff và replay](examples/quickstart/debug.py) | So sánh trạng thái trước và sau một lần ghi |
| [Ba driver VDP](examples/quickstart/vdp.py) | Kiểm tra phiên bản trước khi ghi với Go, Python và TypeScript |

## Viết driver

Đọc [hướng dẫn mười phút](docs/WRITING_A_DRIVER.md) hoặc [đặc tả VDP v1](docs/VDP_V1_SPEC.md). Mỗi driver tham chiếu hỗ trợ truy vấn, đọc, ghi, hoàn tác và đăng ký sự kiện. [Bộ kiểm thử](sdk/vdp/conformance/reference_test.go) chạy 116 trường hợp cho mỗi driver tham chiếu.

| SDK | Driver chạy được | Yêu cầu |
| --- | --- | --- |
| [Go](sdk/vdp/go/) | [demo --stdio](examples/drivers/demo/) | Go 1.27 |
| [Python](sdk/vdp/python/) | [example_driver.py](sdk/vdp/python/example_driver.py) | Python 3.10+, thư viện chuẩn |
| [TypeScript](sdk/vdp/ts/) | [example_driver.ts](sdk/vdp/ts/example_driver.ts) · [JS](sdk/vdp/ts/example_driver.js) | Node 24+ |

Xem thêm ví dụ [Rust](sdk/vdp/rust/example.rs) và [C++20](sdk/vdp/cpp/example.cpp).

## Kết nối trợ lý lập trình

Thêm [cấu hình MCP](examples/quickstart/mcp.json) vào ứng dụng có thể tìm thấy `voodoo` trên PATH.

```json
{
  "mcpServers": {
    "voodoo": { "command": "voodoo", "args": ["mcp"] }
  }
}
```

Thử yêu cầu *“Gọi `inspect_vdp` để liệt kê các driver đã kết nối. Giữ nguyên trạng thái.”* Danh sách trống là bình thường trong hồ sơ mới. [30 công cụ](mcp.json) · [Ví dụ MCP](docs/MCP_RECIPES.md) · [Cấu hình Codex](examples/quickstart/config.toml)

## Hiệu năng

[Trung vị ba lần đo trên Windows 11 và Intel Core i3-1215U](docs/BENCHMARKS.md) là **186 µs** cho một lần đọc VDP qua stdio, **365 µs** cho một lượt HTTP khứ hồi có xác thực và **3,50 ms** cho một lần ghi nhật ký có đồng bộ. Tái sử dụng bộ đệm giảm cấp phát cho mỗi khung ghi từ **288 xuống 112 B**, khung đọc từ **320 xuống 224 B**. Thời gian xử lý từng khung tăng nhẹ.

## Driver cục bộ

CLI và tám driver có thể biên dịch cho Windows x64, Linux x64 và macOS trên Intel hoặc Apple silicon. Khả năng tương tác trực tiếp tùy thuộc máy chủ. [11 ví dụ thử nghiệm](examples/drivers/recipes/) dùng các chương trình đồng hành riêng trên Windows x64.

### Thay shader

Dùng PowerShell 7 trên Windows x64 và chuẩn bị [môi trường DirectX 12](docs/LOCAL_DEMOS.md#replay-a-shader). Điểm ảnh đổi **đỏ → xanh lá → đỏ** khi thay shader rồi hoàn tác.

```powershell
& ./drivers/gfx/build.ps1 -Backend dx12
go run -mod=readonly ./examples/drivers/demo -replay gfx dx12
```

## Cài đặt

Từ thư mục gốc, chạy `go install ./cmd/voodoo`. Thêm thư mục bin của Go vào PATH và chạy `voodoo doctor`.

<details>
<summary>Cài từ bản phát hành</summary>

Chỉ dùng khi [bản phát hành](https://github.com/datphalm/Voodoo/releases) có đủ tệp cần thiết. Đọc tập lệnh sau khi tải trước khi chạy. Các tệp thực thi Windows chưa được ký.

```powershell
Invoke-WebRequest https://github.com/datphalm/Voodoo/releases/latest/download/install.ps1 -OutFile install.ps1
.\install.ps1
```

```sh
curl -fL https://github.com/datphalm/Voodoo/releases/latest/download/install.sh -o install.sh
sh install.sh
```

[Kiểm tra mã băm, cài và gỡ thủ công](packaging/README.md)

</details>

## Hoàn tác và khôi phục

Dùng `voodoo undo --mod <id> --app <app>` để gỡ một mod. Thêm `--isolated` nếu đã dùng hồ sơ riêng. Lệnh `voodoo undo` không kèm tham số áp dụng trên nhiều phiên. Sau gián đoạn, `voodoo undo --recover` thử lại các mục đang chờ. Tin nhắn đã gửi và dữ liệu đã ghi ra ngoài có thể còn nguyên. [Giới hạn hoàn tác](DISCLAIMER.md#rollback-boundaries) · [Bảo mật](SECURITY.md)

## Đóng góp

Bạn muốn thay đổi điều gì trong phần mềm mình dùng mỗi ngày? [Đề xuất mod](https://github.com/datphalm/Voodoo/issues/new?template=mod_idea.yml) · [Đóng góp mã](CONTRIBUTING.md) · [Báo lỗi](https://github.com/datphalm/Voodoo/issues/new?template=bug_report.yml)

[MIT](LICENSE) © 2026 datphalm · [Lịch sử thay đổi](CHANGELOG.md) · [Nguồn tư liệu](docs/media/README.md)
