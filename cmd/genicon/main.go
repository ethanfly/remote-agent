// Command genicon rasterizes web/public/icon.svg into a multi-resolution
// Windows .ico file and a COFF .syso resource file for zero-CGO embedding.
package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

func render(icon *oksvg.SvgIcon, size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	icon.SetTarget(0, 0, float64(size), float64(size))
	scanner := rasterx.NewScannerGV(size, size, img, img.Bounds())
	raster := rasterx.NewDasher(size, size, scanner)
	// SetTarget transforms path coordinates, but uniform scaling leaves pen widths in pixels.
	for _, path := range icon.SVGPaths {
		path.LineWidth *= icon.Transform.A
		path.DrawTransformed(raster, 1, icon.Transform)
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
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40)) // biSize
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))   // biWidth
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2)) // biHeight (XOR + AND)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))  // biPlanes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32)) // biBitCount
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))  // biCompression (BI_RGB)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(xorSize+andSize))
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))  // biXPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))  // biYPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // biClrUsed
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0)) // biClrImportant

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

// buildRsrcSyso produces a COFF .syso containing .rsrc with RT_ICON (3)
// entries 1..N and RT_GROUP_ICON (14) entry 1 (LANG_NEUTRAL).
func buildRsrcSyso(frames []iconFrame, machine, relocation uint16) []byte {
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

	// Resource data entries use image-relative addresses on all Windows targets.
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
		coffHdrSize    = 20
		secHdrSize     = 40
		relocSize      = 10
		scnCntInitData = 0x00000040
		scnMemRead     = 0x40000000
	)
	ptrRaw := uint32(coffHdrSize + secHdrSize)
	ptrRel := ptrRaw + uint32(len(rsrc))
	ptrSym := ptrRel + uint32(len(relocs)*relocSize)

	var out bytes.Buffer
	// IMAGE_FILE_HEADER
	_ = binary.Write(&out, le, machine)
	_ = binary.Write(&out, le, uint16(1)) // NumberOfSections
	_ = binary.Write(&out, le, uint32(0)) // TimeDateStamp
	_ = binary.Write(&out, le, ptrSym)    // PointerToSymbolTable
	_ = binary.Write(&out, le, uint32(1)) // NumberOfSymbols
	_ = binary.Write(&out, le, uint16(0)) // SizeOfOptionalHeader
	_ = binary.Write(&out, le, uint16(0)) // Characteristics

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
		_ = binary.Write(&out, le, relocation)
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

func resources(root string) (map[string][]byte, error) {
	icon, err := oksvg.ReadIcon(filepath.Join(root, "web", "public", "icon.svg"), oksvg.StrictErrorMode)
	if err != nil {
		return nil, err
	}
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	frames := make([]iconFrame, 0, len(sizes))
	for _, s := range sizes {
		img := render(icon, s)
		var data []byte
		if s >= 256 {
			data = encodePNGFrame(img)
		} else {
			data = encodeBMPFrame(img)
		}
		frames = append(frames, iconFrame{size: s, data: data})
	}

	files := map[string][]byte{filepath.Join(root, "cmd", "agentd", "icon.ico"): buildICO(frames)}
	for arch, target := range map[string]struct{ machine, relocation uint16 }{
		"amd64": {pe.IMAGE_FILE_MACHINE_AMD64, 0x0003},
		"arm64": {pe.IMAGE_FILE_MACHINE_ARM64, 0x0002},
		"386":   {pe.IMAGE_FILE_MACHINE_I386, 0x0007},
	} {
		path := filepath.Join(root, "internal", "winicon", "resource_windows_"+arch+".syso")
		files[path] = buildRsrcSyso(frames, target.machine, target.relocation)
	}
	return files, nil
}

func main() {
	files, err := resources(".")
	if err != nil {
		panic(err)
	}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			panic(err)
		}
		fmt.Printf("Generated %s (%d bytes)\n", path, len(data))
	}
}
