// Command genicon rasterizes web/public/icon.svg into a multi-resolution
// Windows .ico file and a COFF .syso resource file for zero-CGO embedding.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

type vec2 struct{ x, y float64 }

func distToSegment(px, py float64, a, b vec2) float64 {
	vx, vy := b.x-a.x, b.y-a.y
	wx, wy := px-a.x, py-a.y
	lenSq := vx*vx + vy*vy
	if lenSq == 0 {
		return math.Hypot(wx, wy)
	}
	t := (wx*vx + wy*vy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	cx, cy := a.x+t*vx, a.y+t*vy
	return math.Hypot(px-cx, py-cy)
}

func sdRoundedRect(px, py, cx, cy, hw, hh, r float64) float64 {
	qx := math.Abs(px-cx) - (hw - r)
	qy := math.Abs(py-cy) - (hh - r)
	ox := math.Max(qx, 0)
	oy := math.Max(qy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(qx, qy), 0) - r
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func blendOver(dst [4]float64, r, g, b, a float64) [4]float64 {
	if a <= 0 {
		return dst
	}
	outA := a + dst[3]*(1-a)
	if outA <= 0 {
		return [4]float64{}
	}
	return [4]float64{
		(r*a + dst[0]*dst[3]*(1-a)) / outA,
		(g*a + dst[1]*dst[3]*(1-a)) / outA,
		(b*a + dst[2]*dst[3]*(1-a)) / outA,
		outA,
	}
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

// sampleIcon matches web/public/icon.svg (viewBox 0 0 128 128) in normalized coordinates.
func sampleIcon(x, y, aa float64) [4]float64 {
	// Outer rounded rect: 0..128, rx=28, fill=#0f172a
	dBg := sdRoundedRect(x, y, 64, 64, 64, 64, 28)
	bgA := clamp01(0.5 - dBg/aa)
	col := blendOver([4]float64{}, 0x0f/255.0, 0x17/255.0, 0x2a/255.0, bgA)
	if col[3] <= 0.001 {
		return col
	}

	// Inner rounded rect border: x=14..114, y=14..114, rx=20, stroke=6, gradient #38bdf8 -> #6366f1
	dInner := sdRoundedRect(x, y, 64, 64, 50, 50, 20)
	strokeHalf := 3.0
	dBorder := math.Abs(dInner) - strokeHalf
	borderA := clamp01(0.5 - dBorder/aa)
	if borderA > 0 {
		t := clamp01(((x-14)+(y-14)) / 200.0)
		gr := lerp(0x38/255.0, 0x63/255.0, t)
		gg := lerp(0xbd/255.0, 0x66/255.0, t)
		gb := lerp(0xf8/255.0, 0xf1/255.0, t)
		col = blendOver(col, gr, gg, gb, borderA*bgA)
	}

	// Chevron prompt: M38 48 L58 64 L38 80, stroke=8 (#38bdf8), round caps/joins
	dChev := math.Min(
		distToSegment(x, y, vec2{38, 48}, vec2{58, 64}),
		distToSegment(x, y, vec2{58, 64}, vec2{38, 80}),
	) - 4.0
	chevA := clamp01(0.5 - dChev/aa)
	col = blendOver(col, 0x38/255.0, 0xbd/255.0, 0xf8/255.0, chevA)

	// Cursor underscore: (66, 80) -> (90, 80), stroke=8 (#a5b4fc), round cap
	dLine := distToSegment(x, y, vec2{66, 80}, vec2{90, 80}) - 4.0
	lineA := clamp01(0.5 - dLine/aa)
	col = blendOver(col, 0xa5/255.0, 0xb4/255.0, 0xfc/255.0, lineA)

	// Online status dot: cx=90, cy=44, r=7 (#34d399)
	dDot := math.Hypot(x-90, y-44) - 7.0
	dotA := clamp01(0.5 - dDot/aa)
	col = blendOver(col, 0x34/255.0, 0xd3/255.0, 0x99/255.0, dotA)

	return col
}

func render(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const ss = 4
	aa := 128.0 / float64(size)
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var acc [4]float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					u := (float64(px) + (float64(sx)+0.5)/ss) * aa
					v := (float64(py) + (float64(sy)+0.5)/ss) * aa
					c := sampleIcon(u, v, math.Max(aa*0.9, 0.45))
					acc[0] += c[0] * c[3]
					acc[1] += c[1] * c[3]
					acc[2] += c[2] * c[3]
					acc[3] += c[3]
				}
			}
			a := acc[3] / float64(ss*ss)
			if a <= 0 {
				continue
			}
			r := acc[0] / acc[3]
			g := acc[1] / acc[3]
			b := acc[2] / acc[3]
			img.SetNRGBA(px, py, color.NRGBA{
				R: uint8(math.Round(clamp01(r) * 255)),
				G: uint8(math.Round(clamp01(g) * 255)),
				B: uint8(math.Round(clamp01(b) * 255)),
				A: uint8(math.Round(clamp01(a) * 255)),
			})
		}
	}
	return img
}

type iconFrame struct {
	size int
	data []byte
}

// encodeBMPFrame builds a 32-bit BGRA BITMAPINFOHEADER + XOR pixels + 1-bit AND mask
// (bottom-up), accepted by every Windows Explorer version and tray API.
func encodeBMPFrame(img *image.NRGBA) []byte {
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()
	andStride := ((w + 31) / 32) * 4
	xorSize := w * h * 4
	andSize := andStride * h

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))        // biSize
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))          // biWidth
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))        // biHeight (XOR + AND)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))         // biPlanes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))        // biBitCount
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))         // biCompression (BI_RGB)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(xorSize+andSize))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))          // biXPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))          // biYPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))         // biClrUsed
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))         // biClrImportant

	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			buf.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	andMask := make([]byte, andSize)
	for y := h - 1; y >= 0; y-- {
		row := (h - 1 - y) * andStride
		for x := 0; x < w; x++ {
			if img.NRGBAAt(x, y).A < 128 {
				andMask[row+(x/8)] |= 1 << (7 - uint(x%8))
			}
		}
	}
	buf.Write(andMask)
	return buf.Bytes()
}

func encodePNGFrame(img *image.NRGBA) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func buildICO(frames []iconFrame) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // type = ICO
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(frames)))

	offset := uint32(6 + 16*len(frames))
	for _, fr := range frames {
		dim := byte(fr.size)
		if fr.size >= 256 {
			dim = 0
		}
		buf.WriteByte(dim)
		buf.WriteByte(dim)
		buf.WriteByte(0) // color count
		buf.WriteByte(0) // reserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fr.data)))
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += uint32(len(fr.data))
	}
	for _, fr := range frames {
		buf.Write(fr.data)
	}
	return buf.Bytes()
}

func buildGroupIconData(frames []iconFrame) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(frames)))
	for i, fr := range frames {
		dim := byte(fr.size)
		if fr.size >= 256 {
			dim = 0
		}
		buf.WriteByte(dim)
		buf.WriteByte(dim)
		buf.WriteByte(0)
		buf.WriteByte(0)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fr.data)))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(i+1)) // RT_ICON resource ID
	}
	return buf.Bytes()
}

// buildRsrcSyso produces a COFF x86_64 .syso containing .rsrc with RT_ICON (3)
// entries 1..N and RT_GROUP_ICON (14) entry 1 (LANG_NEUTRAL).
func buildRsrcSyso(frames []iconFrame) []byte {
	const (
		rtIcon      = 3
		rtGroupIcon = 14
		langNeutral = 0
		dirHdrSize  = 16
		dirEntSize  = 8
		dataEntSize = 16
	)

	nIcons := len(frames)
	groupData := buildGroupIconData(frames)

	// Layout of directory tables:
	//   rootDir:    16 + 2*8  = 32 bytes (types 3, 14)
	//   iconDir:    16 + n*8  bytes (IDs 1..n)
	//   groupDir:   16 + 1*8  = 24 bytes (ID 1)
	//   iconLangs:  n * (16 + 8) bytes
	//   groupLang:  1 * (16 + 8) = 24 bytes
	//   dataEnts:   (n + 1) * 16 bytes
	//   rawData:    4-byte aligned blobs
	offRoot := 0
	offIconDir := offRoot + dirHdrSize + 2*dirEntSize
	offGroupDir := offIconDir + dirHdrSize + nIcons*dirEntSize
	offIconLangs := offGroupDir + dirHdrSize + dirEntSize
	offGroupLang := offIconLangs + nIcons*(dirHdrSize+dirEntSize)
	offDataEnts := offGroupLang + dirHdrSize + dirEntSize
	offRawStart := offDataEnts + (nIcons+1)*dataEntSize

	// Calculate raw blob offsets (4-byte aligned).
	rawOff := offRawStart
	iconRawOffs := make([]int, nIcons)
	for i, fr := range frames {
		iconRawOffs[i] = rawOff
		rawOff += (len(fr.data) + 3) &^ 3
	}
	groupRawOff := rawOff
	totalRsrc := groupRawOff + ((len(groupData) + 3) &^ 3)

	rsrc := make([]byte, totalRsrc)
	le := binary.LittleEndian

	writeDirHdr := func(off, idCount int) {
		le.PutUint16(rsrc[off+14:], uint16(idCount))
	}
	writeDirEnt := func(off int, id uint32, subOff int, isDir bool) {
		le.PutUint32(rsrc[off:], id)
		v := uint32(subOff)
		if isDir {
			v |= 0x80000000
		}
		le.PutUint32(rsrc[off+4:], v)
	}

	// Root directory
	writeDirHdr(offRoot, 2)
	writeDirEnt(offRoot+dirHdrSize, rtIcon, offIconDir, true)
	writeDirEnt(offRoot+dirHdrSize+dirEntSize, rtGroupIcon, offGroupDir, true)

	// Level 2: RT_ICON
	writeDirHdr(offIconDir, nIcons)
	for i := 0; i < nIcons; i++ {
		langOff := offIconLangs + i*(dirHdrSize+dirEntSize)
		dataEntOff := offDataEnts + i*dataEntSize
		writeDirEnt(offIconDir+dirHdrSize+i*dirEntSize, uint32(i+1), langOff, true)
		writeDirHdr(langOff, 1)
		writeDirEnt(langOff+dirHdrSize, langNeutral, dataEntOff, false)
	}

	// Level 2: RT_GROUP_ICON
	writeDirHdr(offGroupDir, 1)
	groupDataEntOff := offDataEnts + nIcons*dataEntSize
	writeDirEnt(offGroupDir+dirHdrSize, 1, offGroupLang, true)
	writeDirHdr(offGroupLang, 1)
	writeDirEnt(offGroupLang+dirHdrSize, langNeutral, groupDataEntOff, false)

	// Resource data entries + relocations (IMAGE_REL_AMD64_ADDR32NB = 0x0003)
	type reloc struct {
		vaddr uint32
	}
	var relocs []reloc
	for i, fr := range frames {
		de := offDataEnts + i*dataEntSize
		le.PutUint32(rsrc[de:], uint32(iconRawOffs[i]))
		le.PutUint32(rsrc[de+4:], uint32(len(fr.data)))
		relocs = append(relocs, reloc{vaddr: uint32(de)})
		copy(rsrc[iconRawOffs[i]:], fr.data)
	}
	le.PutUint32(rsrc[groupDataEntOff:], uint32(groupRawOff))
	le.PutUint32(rsrc[groupDataEntOff+4:], uint32(len(groupData)))
	relocs = append(relocs, reloc{vaddr: uint32(groupDataEntOff)})
	copy(rsrc[groupRawOff:], groupData)

	const (
		coffHdrSize = 20
		secHdrSize  = 40
		relocSize   = 10
		machineAMD64 = 0x8664
		relAMD64ADDR32NB = 0x0003
		scnCntInitData = 0x00000040
		scnMemRead     = 0x40000000
	)
	ptrRaw := uint32(coffHdrSize + secHdrSize)
	ptrRel := ptrRaw + uint32(len(rsrc))
	ptrSym := ptrRel + uint32(len(relocs)*relocSize)

	var out bytes.Buffer
	// IMAGE_FILE_HEADER
	_ = binary.Write(&out, le, uint16(machineAMD64))
	_ = binary.Write(&out, le, uint16(1))       // NumberOfSections
	_ = binary.Write(&out, le, uint32(0))       // TimeDateStamp
	_ = binary.Write(&out, le, ptrSym)          // PointerToSymbolTable
	_ = binary.Write(&out, le, uint32(1))       // NumberOfSymbols
	_ = binary.Write(&out, le, uint16(0))       // SizeOfOptionalHeader
	_ = binary.Write(&out, le, uint16(0))       // Characteristics

	// IMAGE_SECTION_HEADER
	var secName [8]byte
	copy(secName[:], ".rsrc")
	out.Write(secName[:])
	_ = binary.Write(&out, le, uint32(0)) // VirtualSize
	_ = binary.Write(&out, le, uint32(0)) // VirtualAddress
	_ = binary.Write(&out, le, uint32(len(rsrc)))
	_ = binary.Write(&out, le, ptrRaw)
	_ = binary.Write(&out, le, ptrRel)
	_ = binary.Write(&out, le, uint32(0)) // PointerToLineNumbers
	_ = binary.Write(&out, le, uint16(len(relocs)))
	_ = binary.Write(&out, le, uint16(0)) // NumberOfLineNumbers
	_ = binary.Write(&out, le, uint32(scnCntInitData|scnMemRead))

	out.Write(rsrc)

	for _, r := range relocs {
		_ = binary.Write(&out, le, r.vaddr)
		_ = binary.Write(&out, le, uint32(0)) // SymbolTableIndex (.rsrc)
		_ = binary.Write(&out, le, uint16(relAMD64ADDR32NB))
	}

	// IMAGE_SYMBOL (18 bytes) for .rsrc section
	out.Write(secName[:])
	_ = binary.Write(&out, le, uint32(0)) // Value
	_ = binary.Write(&out, le, int16(1))  // SectionNumber (1-based)
	_ = binary.Write(&out, le, uint16(0)) // Type
	out.WriteByte(3)                      // StorageClass = IMAGE_SYM_CLASS_STATIC
	out.WriteByte(0)                      // NumberOfAuxSymbols

	// Empty string table (size = 4)
	_ = binary.Write(&out, le, uint32(4))

	return out.Bytes()
}

func main() {
	sizes := []int{16, 24, 32, 48, 64, 256}
	frames := make([]iconFrame, 0, len(sizes))
	for _, s := range sizes {
		img := render(s)
		var data []byte
		if s >= 256 {
			data = encodePNGFrame(img)
		} else {
			data = encodeBMPFrame(img)
		}
		frames = append(frames, iconFrame{size: s, data: data})
	}

	ico := buildICO(frames)
	syso := buildRsrcSyso(frames)

	outDir := filepath.Join("cmd", "agentd")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		panic(err)
	}
	icoPath := filepath.Join(outDir, "icon.ico")
	sysoPath := filepath.Join(outDir, "resource_windows_amd64.syso")
	if err := os.WriteFile(icoPath, ico, 0o644); err != nil {
		panic(err)
	}
	if err := os.WriteFile(sysoPath, syso, 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("Generated %s (%d bytes) and %s (%d bytes)\n", icoPath, len(ico), sysoPath, len(syso))
}
