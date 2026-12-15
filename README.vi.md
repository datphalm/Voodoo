<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/voodoo-logo-dark.svg" />
    <img src="docs/assets/voodoo-logo-light.svg" width="300" alt="Voodoo" />
  </picture>
</p>

<h2 align="center">Mod anything.</h2>
<p align="center">Thêm tính năng cho ứng dụng đang chạy mà không sửa mã nguồn của ứng dụng đó.<br/>
Voodoo chạy trên máy của bạn, kết nối các ứng dụng và biến thao tác thành bản mod có thể dùng lại.</p>
<p align="center">
  <a href="#demo">Bốn demo</a> · <a href="#python-go">Chạy thử</a> · <a href="mods/">15 mod</a> · <a href="docs/WRITING_A_DRIVER.md">Driver</a> · <a href="#mcp">MCP</a> · <a href="README.md">English</a>
</p>

<p align="center">
  <strong>Xem bản lồng tiếng · 52 giây</strong> · <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/voodoo-vi.mp4">Tiếng Việt</a> · <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/voodoo.mp4">English</a> · <a href="docs/media/README.md">Tệp gốc và lời thoại</a>
</p>

## Demo

<table>
<tr>
<td width="50%" valign="top">
<strong>Nhìn xuyên mô hình Three.js</strong><br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/01-webgl.mp4"><img width="100%" src="docs/media/webgl.webp" alt="Thành phố đang xoay chuyển qua các chế độ X-ray, CRT và khung lưới." /></a><br/>
Đổi cách vẽ mà không tải lại trang.<br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/01-webgl.mp4">Xem</a> · <a href="mods/canvas-xray-shader/mod.toml">Mã</a> · <a href="docs/LOCAL_DEMOS.md#3-switch-webgl-passes">Thử</a>
</td>
<td width="50%" valign="top">
<strong>Ghim cửa sổ vào Terminal</strong><br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/02-window-portal.mp4"><img width="100%" src="docs/media/window-portal.webp" alt="Khung radar đi theo Terminal khi di chuyển và biến mất khi gỡ mod." /></a><br/>
Kéo Terminal, khung xem trước đi theo.<br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/02-window-portal.mp4">Xem</a> · <a href="mods/window-portal/mod.toml">Mã</a> · <a href="docs/LOCAL_DEMOS.md#2-dock-a-live-window">Thử</a>
</td>
</tr>
<tr>
<td valign="top">
<strong>Nối hai cửa sổ VS Code</strong><br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/03-vscode.mp4"><img width="100%" src="docs/media/vscode.webp" alt="Hai cửa sổ VS Code cùng hiển thị thao tác gõ và con trỏ của nhau." /></a><br/>
Cùng gõ, cùng sửa, không cần tiện ích.<br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/03-vscode.mp4">Xem</a> · <a href="mods/vscode-live-coop/mod.js">Mã</a> · <a href="docs/LOCAL_DEMOS.md#4-pair-in-vs-code-without-extensions">Thử</a>
</td>
<td valign="top">
<strong>Dùng Notepad điều khiển Chrome</strong><br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/04-notepad-chrome.mp4"><img width="100%" src="docs/media/notepad-chrome.webp" alt="Gõ night vào tài liệu Notepad đã chọn để chuyển ngày và đêm trong Chrome." /></a><br/>
Gõ <code>night</code> ở đây, đổi màu trời bên kia.<br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/04-notepad-chrome.mp4">Xem</a> · <a href="mods/dino-multiverse/mod.toml">Mã</a> · <a href="docs/LOCAL_DEMOS.md#1-control-chrome-from-notepad">Thử</a>
</td>
</tr>
</table>

Bấm vào ảnh để xem qua jsDelivr. [Bốn video gốc trên GitHub](docs/media/README.md#what-you-see) được quay trên Windows và không có âm thanh.

Mô hình [Littlest Tokyo](docs/media/README.md#credits) của Glen Fox được phát hành theo CC BY 4.0. Khi bạn chạy thử, trình khởi chạy dùng cảnh WebGL cục bộ và hai vùng soạn thảo tạm trong VS Code để tách demo khỏi dự án đang mở.

## Thử mod chính thư mục chứa bốn video

Trong [thư mục này](docs/media/clips/) chỉ có bốn tệp MP4. Chạy máy chủ có sẵn của Python, trình duyệt sẽ hiện danh sách liên kết. Bật [Video Shelf](mods/video-shelf/mod.js) và bốn trình phát xuất hiện ngay trong tab đó. Khi bạn mở video tiếp theo, video đang phát tự dừng.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/shelf-vi.mp4"><img width="100%" src="docs/media/shelf.webp" alt="Bốn đường dẫn trở thành bốn trình phát rồi trở lại như cũ. Máy chủ chỉ nhận một yêu cầu tải trang." /></a>

**Xem trong 21 giây** · <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/shelf-vi.mp4">Tiếng Việt</a> · <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/shelf.mp4">English</a> · [Tệp gốc và lời thoại](docs/media/README.md#video-shelf)

<details>
<summary>Chạy thử bằng Python, Chrome và Go</summary>

Mở hai cửa sổ dòng lệnh tại thư mục gốc của repo. Cần Python 3.10+, Chrome và Go 1.27. Dùng phiên Chrome biệt lập chưa chạy mod nào khác. Trên Windows, thay `python3` bằng `python`.

Ở cửa sổ đầu, chỉ phục vụ thư mục chứa video qua địa chỉ cục bộ.

```sh
python3 -m http.server 8000 --bind 127.0.0.1 --directory docs/media/clips
```

Ở cửa sổ còn lại, chạy từng lệnh và quan sát tab Chrome sau mỗi bước.

```sh
go run ./cmd/voodoo attach chrome --isolated --url http://127.0.0.1:8000/
go run ./cmd/voodoo apply mods/video-shelf chrome --isolated --tab http://127.0.0.1:8000/ --lock
go run ./cmd/voodoo undo --mod video-shelf --app chrome --isolated
```

Sau lệnh cuối, bốn liên kết ban đầu hiện lại. Kiểm tra nhật ký ở cửa sổ thứ nhất. Chỉ có một dòng `GET / HTTP/1.1` cho trang, các tệp video có yêu cầu riêng. Đóng cửa sổ Chrome biệt lập và nhấn Ctrl+C để dừng máy chủ. [Giới hạn và cách dọn dẹp](docs/LOCAL_DEMOS.md#video-shelf).

</details>

## Tại sao một mod dùng được ở nhiều nơi?

Mỗi bộ kết nối xác định phần trạng thái mà Voodoo có thể đọc hoặc thay đổi. [Đồ thị chung](internal/graph/) cho phép truy vấn phần tử trình duyệt, điều khiển Windows và trạng thái do driver cung cấp. Một quy tắc có thể nhận sự kiện ở một ứng dụng rồi thực hiện hành động ở ứng dụng khác.

Ví dụ, sau khi bạn chọn cửa sổ nguồn và đích, [Window Portal](mods/window-portal/mod.toml) dùng quy tắc sau để ghim khung xem trực tiếp.

```toml
[rules.preview]
trigger = "apply"
action = "graft.attach"
args = '{"destination":{"left":8,"top":40,"right":344,"bottom":229},"fit":"cover","clientOnly":true,"opacity":255}'
```

Windows vẽ khung xem. Mod khai báo vị trí, kích thước và quyền cần thiết. [Trình khởi chạy](scripts/demos/demo-window-portal.ps1) kiểm tra khung đi theo cửa sổ đích và được gỡ khi kết thúc.

## Python, Go

**Ghi thao tác bằng Python. Phát lại trên Go.** [Ví dụ này](examples/quickstart/portable.py) bật một bóng đèn mô phỏng, ngắt kết nối driver Python và biên dịch thao tác đã ghi thành bản mod có `voodoo.lock`. Driver Go cung cấp cùng thuộc tính để chạy lại và kiểm tra hoàn tác. Cả hai chạy trên máy của bạn, không gọi mô hình AI.

Từ thư mục gốc của repo, dùng Go 1.27 và Python 3.10+.

```sh
python3 -B examples/quickstart/portable.py
```

Tìm dòng `power = false (revision 2)`. Driver Go khởi đầu ở phiên bản 0. Lần bật tăng số phiên bản lên 1, lần hoàn tác tăng lên 2. Muốn áp dụng cho ứng dụng khác, bạn cần thao tác có thể phát lại và driver tương thích.

- **Chỉ có Go** · Chạy `go run ./cmd/voodoo demo` để thử một quy tắc trong bộ nhớ.
- **Không muốn cài thêm** · Chọn **Code → Download ZIP**, giải nén rồi mở `docs/index.html` để xem hai video lồng tiếng, bốn bản quay gốc và danh mục mod.
- **Windows** · Xem [điều kiện và lệnh chạy](docs/LOCAL_DEMOS.md#four-demos). Chọn hai cửa sổ thử nghiệm mà bạn có quyền thay đổi. Nhấn Esc để hủy trước khi bắt đầu.

```powershell
powershell -STA -NoProfile -File .\scripts\demos\demo-window-portal.ps1 -Pick -Seconds 120
```

## MCP

Cài CLI bằng `go install ./cmd/voodoo`. Thêm thư mục chứa chương trình vào PATH, chạy `voodoo doctor`, rồi thêm [cấu hình MCP](examples/quickstart/mcp.json) vào công cụ lập trình của bạn.

```json
{
  "mcpServers": {
    "voodoo": { "command": "voodoo", "args": ["mcp"] }
  }
}
```

Thử yêu cầu *“Gọi `inspect_vdp` để liệt kê các driver đã kết nối. Giữ nguyên trạng thái.”* Khi chưa kết nối driver nào, danh sách trống là bình thường.

[30 công cụ](mcp.json) · [Ví dụ MCP](docs/MCP_RECIPES.md) · [Viết driver](docs/WRITING_A_DRIVER.md) · [Các phép đo](benchmarks/RESULTS.md)

## Gỡ mod

Dùng `voodoo undo --mod <id> --app <app>` để gỡ riêng một mod. Thêm `--isolated` nếu đã dùng chế độ biệt lập. Lệnh `voodoo undo` không có tham số ảnh hưởng đến nhiều phiên. Voodoo chỉ có thể khôi phục các thao tác đã theo dõi khi trạng thái đích còn phù hợp. Tin nhắn đã gửi và tác động lên máy chủ bên ngoài có thể tồn tại. [Giới hạn](DISCLAIMER.md) · [Bảo mật](SECURITY.md)

Bạn muốn kết nối hai ứng dụng nào? [Gợi ý một mod](https://github.com/datphalm/Voodoo/issues/new?template=mod_idea.yml) · [Đóng góp](CONTRIBUTING.md) · [MIT](LICENSE)
