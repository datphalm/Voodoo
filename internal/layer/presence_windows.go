package layer

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"syscall"
	"unsafe"
)

var (
	newDC    = gdi.NewProc("CreateCompatibleDC")
	freeDC   = gdi.NewProc("DeleteDC")
	newDIB   = gdi.NewProc("CreateDIBSection")
	freeGDI  = gdi.NewProc("DeleteObject")
	newFont  = gdi.NewProc("CreateFontW")
	gdiFlush = gdi.NewProc("GdiFlush")
	present  = user32.NewProc("UpdateLayeredWindow")
)

type glyphRun struct {
	text  string
	wide  []uint16
	width int32
}

type presenceSurface struct {
	glyphs                               [9]glyphRun
	dc, bitmap, oldBitmap, font, oldFont uintptr
	pixels                               []uint32
	width, height                        int32
	dirty                                [9]rect
	count                                int
	shown                                Presence
}

func (s *presenceSurface) close() {
	if s.oldBitmap != 0 {
		selectObject.Call(s.dc, s.oldBitmap)
	}
	if s.bitmap != 0 {
		freeGDI.Call(s.bitmap)
	}
	if s.oldFont != 0 {
		selectObject.Call(s.dc, s.oldFont)
	}
	if s.font != 0 {
		freeGDI.Call(s.font)
	}
	if s.dc != 0 {
		freeDC.Call(s.dc)
	}
	*s = presenceSurface{}
}

func (s *presenceSurface) resize(w, h int32) error {
	if s.width == w && s.height == h {
		return nil
	}
	if w < 1 || h < 1 || int64(w)*int64(h) > 16<<20 {
		return errors.New("presence surface exceeds bounds")
	}
	s.close()
	s.dc, _, _ = newDC.Call(0)
	if s.dc == 0 {
		return errors.New("cannot create presence DC")
	}
	// A top-down, 32-bit BI_RGB DIB provides exactly the BGRA order that
	// UpdateLayeredWindow requires for premultiplied per-pixel alpha.
	info := [10]int32{40, w, -h, 32<<16 | 1}
	var ptr unsafe.Pointer
	s.bitmap, _, _ = newDIB.Call(s.dc, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&ptr)), 0, 0)
	if s.bitmap == 0 || ptr == nil {
		return errors.New("cannot allocate presence surface")
	}
	s.oldBitmap, _, _ = selectObject.Call(s.dc, s.bitmap)
	face, _ := syscall.UTF16PtrFromString("Segoe UI")
	s.font, _, _ = newFont.Call(^uintptr(13), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(face)))
	if s.font == 0 || s.oldBitmap == 0 {
		return errors.New("cannot select presence bitmap or font")
	}
	s.oldFont, _, _ = selectObject.Call(s.dc, s.font)
	if s.oldFont == 0 {
		return errors.New("cannot select presence font")
	}
	setBGMode.Call(s.dc, 1)
	s.width, s.height = w, h
	s.pixels = unsafe.Slice((*uint32)(ptr), int(w)*int(h))
	clear(s.pixels)
	return nil
}

func (s *presenceSurface) region(r rect, fn func([]uint32)) {
	x1, x2 := max(int32(0), r.left), min(s.width, r.right)
	if x1 >= x2 {
		return
	}
	for y := max(int32(0), r.top); y < min(s.height, r.bottom); y++ {
		fn(s.pixels[y*s.width+x1 : y*s.width+x2])
	}
}

func (s *presenceSurface) remember(x, y, w, h int32) {
	s.dirty[s.count] = rect{x, y, x + w, y + h}
	s.count++
}

// Coverage is applied to all four channels. Color-keyed edges cannot blend
// a cursor correctly over both dark and light documents.
func (s *presenceSurface) pixel(x, y int32, rgb uint32, alpha int) {
	if x < 0 || y < 0 || x >= s.width || y >= s.height || alpha <= 0 {
		return
	}
	offset := y*s.width + x
	if alpha >= 255 {
		s.pixels[offset] = rgb | 0xff000000
		return
	}
	old := s.pixels[offset]
	a, b := uint32(alpha), uint32(255-alpha)
	var color uint32
	for shift := 0; shift <= 24; shift += 8 {
		src := (rgb | 0xff000000) >> shift & 255
		color |= ((src*a + (old>>shift&255)*b + 127) / 255) << shift
	}
	s.pixels[offset] = color
}

func (s *presenceSurface) rounded(x, y, w, h, r int32, color uint32) {
	for j := int32(0); j < h; j++ {
		dy := max(int32(0), r-min(j, h-1-j))
		for i := int32(0); i < w; i++ {
			dx := max(int32(0), r-min(i, w-1-i))
			alpha := 255
			if dx > 0 && dy > 0 {
				alpha = int((float64(r) + 0.5 - math.Sqrt(float64(dx*dx+dy*dy))) * 255)
			}
			s.pixel(x+i, y+j, color, alpha)
		}
	}
}

func (s *presenceSurface) label(x, y, w, h int32, b []uint16, ink uint32) {
	r := rect{x, y, x + w, y + h}
	setTextColor.Call(s.dc, uintptr((ink&255)<<16|ink&0xff00|ink>>16&255))
	const singleLine, verticalCenter, noPrefix, ellipsis = 0x20, 4, 0x800, 0x8000
	drawText.Call(s.dc, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)-1), uintptr(unsafe.Pointer(&r)), singleLine|verticalCenter|noPrefix|ellipsis)
	// GDI writes RGB but clears alpha. These runs lie entirely inside the
	// opaque panel, so restore only their alpha after flushing the batch.
	gdiFlush.Call()
	s.region(r, func(row []uint32) {
		for i := range row {
			row[i] |= 0xff000000
		}
	})
}

var pointerMask = func() (mask [24][20]uint8) {
	poly := [...][2]int{{1, 1}, {2, 20}, {7, 15}, {11, 23}, {15, 21}, {11, 13}, {19, 13}}
	for y := range mask {
		for x := range mask[y] {
			for dy := range 4 {
				for dx := range 4 {
					px, py := float64(x)+(float64(dx)+.5)/4, float64(y)+(float64(dy)+.5)/4
					inside := false
					prev := poly[len(poly)-1]
					for _, p := range poly {
						a, b := float64(prev[1]), float64(p[1])
						if (a > py) != (b > py) && px < float64(prev[0])+(py-a)*float64(p[0]-prev[0])/(b-a) {
							inside = !inside
						}
						prev = p
					}
					if inside {
						mask[y][x]++
					}
				}
			}
		}
	}
	return
}()

func (s *presenceSurface) cursor(p Cursor, i int) {
	colors := [...]uint32{0x65ebc1, 0xffb65f, 0xbda6ff, 0x77cdff, 0xff91ac}
	accent := colors[i%len(colors)]
	x, y := int32(p.X*float64(s.width)), int32(p.Y*float64(s.height))
	name := &s.glyphs[i]
	if name.text != p.Name {
		name.text = p.Name
		name.wide, _ = syscall.UTF16FromString(p.Name)
		var label rect
		drawText.Call(s.dc, uintptr(unsafe.Pointer(&name.wide[0])), uintptr(len(name.wide)-1), uintptr(unsafe.Pointer(&label)), 0x20|0x400|0x800)
		name.width = min(int32(176), label.right+24)
	}
	w := name.width
	cx, cy := min(x+13, s.width-w-9), min(y+20, s.height-34)
	s.remember(min(x, cx)-2, min(y, cy)-2, max(x+23, cx+w+3)-min(x, cx)+2, max(y+28, cy+32)-min(y, cy)+2)
	s.rounded(cx, cy+2, w, 26, 12, 0x101824)
	s.rounded(cx, cy, w, 26, 12, accent)
	s.label(cx+11, cy+3, w-22, 20, name.wide, 0x111827)
	for _, offset := range [][2]int32{{-1, 0}, {1, 0}, {0, -1}, {0, 1}, {0, 0}} {
		color := uint32(0x101824)
		if offset == [2]int32{} {
			color = accent
		}
		for k, row := range pointerMask {
			for j, n := range row {
				if n != 0 {
					s.pixel(x+int32(j)+offset[0], y+int32(k)+offset[1], color, int(n)*255/16)
				}
			}
		}
	}
}

func (s *presenceSurface) draw(hwnd uintptr, w, h int32, state Presence) (bool, error) {
	if w == 0 || h == 0 {
		return false, nil
	}
	if err := s.resize(w, h); err != nil {
		return false, err
	}
	for _, r := range s.dirty[:s.count] {
		s.region(r, func(row []uint32) { clear(row) })
	}
	s.count = 0
	moving := false
	for i, p := range state.Peers[:state.Count] {
		if !p.Visible {
			continue
		}
		for _, prior := range s.shown.Peers[:s.shown.Count] {
			if prior.ID != p.ID || !prior.Visible {
				continue
			}
			if math.Abs(p.X-prior.X)*float64(w) > .6 || math.Abs(p.Y-prior.Y)*float64(h) > .6 {
				p.X = prior.X + (p.X-prior.X)*.36
				p.Y = prior.Y + (p.Y-prior.Y)*.36
				state.Peers[i] = p
				moving = true
			}
			break
		}
		s.cursor(p, i)
	}
	if state.Code != "" {
		dock := &s.glyphs[8]
		accent := uint32(0x67e9bd)
		if state.Conflict {
			accent = 0xffb65f
		}
		if dock.wide == nil || s.shown.Code != state.Code || s.shown.Count != state.Count || s.shown.Conflict != state.Conflict {
			title := "LIVE   /   " + state.Code + "      " + strconv.Itoa(state.Count+1) + " online"
			if state.Conflict {
				title = "PAUSED   /   edit conflict"
			}
			dock.wide, _ = syscall.UTF16FromString(title)
		}
		const bar = 212
		x, y := max(0, w-bar-24), max(0, h-78)
		s.remember(x, y, bar, 38)
		s.rounded(x, y, bar, 38, 18, 0x283647)
		s.rounded(x+1, y+1, bar-2, 36, 17, 0x111a2a)
		s.rounded(x+12, y+12, 14, 14, 7, 0x253f40)
		s.rounded(x+15, y+15, 8, 8, 4, accent)
		s.label(x+34, y+7, bar-46, 24, dock.wide, 0xf3f8ff)
	}
	s.shown = state
	size := [2]int32{w, h}
	var origin [2]int32
	blend := [4]byte{0, 0, 255, 1}
	if ok, _, err := present.Call(hwnd, 0, 0, uintptr(unsafe.Pointer(&size)), s.dc, uintptr(unsafe.Pointer(&origin)), 0, uintptr(unsafe.Pointer(&blend)), 2); ok == 0 {
		return false, fmt.Errorf("present collaboration overlay: %w", err)
	}
	return moving, nil
}
