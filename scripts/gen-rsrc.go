//go:build ignore

// gen-rsrc.go generates a minimal standards-compliant Windows amd64 COFF .syso
// containing:
//   - RT_MANIFEST (type 24, id 1): Common Controls v6 + PerMonitorV2 DPI + Win10/11 compatibility
//   - RT_ICON (type 3, ids 1..3) + RT_GROUP_ICON (type 14, id 1): crisp multi-size PNG app icon
//
// Zero external dependencies; run via:
//   go run scripts/gen-rsrc.go -out cmd/rclone-relay/rsrc_windows_amd64.syso
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"sort"
)

const appManifestXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="0.3.1.0" processorArchitecture="amd64" name="RcloneRelay.Desktop" type="win32"/>
  <description>Rclone Relay Native Desktop Utility</description>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
      <supportedOS Id="{1f676c76-80e1-4239-95bb-83d0f6d0da78}"/>
      <supportedOS Id="{4a2f28e3-53b9-4441-ba9c-d69d4a4a6e38}"/>
      <supportedOS Id="{35138b9a-5d96-4fbd-8e2d-a2440225f93a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
    </windowsSettings>
  </application>
</assembly>
`

// renderIconPNG draws a crisp rounded cobalt gradient tile with a clean geometric cloud-relay/layers glyph.
func renderIconPNG(size int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	fSize := float64(size)
	pad := fSize * 0.06
	rad := fSize * 0.22
	x0, y0 := pad, pad
	x1, y1 := fSize-pad, fSize-pad

	sdfRoundRect := func(px, py, rx0, ry0, rx1, ry1, r float64) float64 {
		cx := (rx0 + rx1) * 0.5
		cy := (ry0 + ry1) * 0.5
		hx := (rx1-rx0)*0.5 - r
		hy := (ry1-ry0)*0.5 - r
		dx := math.Abs(px-cx) - hx
		dy := math.Abs(py-cy) - hy
		ox := math.Max(dx, 0)
		oy := math.Max(dy, 0)
		return math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - r
	}

	// Render with 2x2 supersampling for smooth anti-aliased edges.
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var sr, sg, sb, sa float64
			for sy := 0; sy < 2; sy++ {
				for sx := 0; sx < 2; sx++ {
					px := float64(x) + 0.25 + 0.5*float64(sx)
					py := float64(y) + 0.25 + 0.5*float64(sy)
					d := sdfRoundRect(px, py, x0, y0, x1, y1, rad)
					if d > 0.7 {
						continue
					}
					cov := math.Max(0, math.Min(1, 0.5-d))
					t := (py - y0) / (y1 - y0)
					u := (px - x0) / (x1 - x0)
					// Cool cobalt-azure top-left to deep royal blue bottom-right
					r := 26.0 + (10.0-26.0)*t + (38.0-26.0)*(1-u)*0.35
					g := 130.0 + (78.0-130.0)*t + (165.0-130.0)*(1-u)*0.3
					b := 248.0 + (208.0-248.0)*t

					// Subtle top specular highlight
					if d > -fSize*0.035 && py < (y0+y1)*0.48 {
						hl := (1.0 - (py-y0)/((y1-y0)*0.48)) * 0.22
						r += (255 - r) * hl
						g += (255 - g) * hl
						b += (255 - b) * hl
					}

					// Draw 3 sleek stacked relay bars + upward arrow chevron in pure white
					nx := (px - fSize*0.5) / fSize
					ny := (py - fSize*0.5) / fSize
					glyph := false
					// Upper chevron (upload arrow)
					if ny >= -0.26 && ny <= -0.02 {
						arm := math.Abs(math.Abs(nx) - (ny + 0.24))
						if arm < 0.048 && math.Abs(nx) <= 0.23 {
							glyph = true
						}
					}
					// Arrow stem
					if math.Abs(nx) <= 0.042 && ny >= -0.20 && ny <= 0.06 {
						glyph = true
					}
					// Two crisp horizontal sliced chunks at bottom (representing streaming slices)
					if sdfRoundRect(nx, ny, -0.24, 0.10, -0.02, 0.19, 0.035) <= 0 {
						glyph = true
					}
					if sdfRoundRect(nx, ny, 0.03, 0.10, 0.24, 0.19, 0.035) <= 0 {
						glyph = true
					}
					if sdfRoundRect(nx, ny, -0.24, 0.22, 0.24, 0.30, 0.035) <= 0 {
						glyph = true
					}

					if glyph {
						r, g, b = 250, 253, 255
					}
					sr += r * cov
					sg += g * cov
					sb += b * cov
					sa += cov
				}
			}
			if sa > 0 {
				img.SetNRGBA(x, y, color.NRGBA{
					R: uint8(math.Round(math.Min(255, sr/sa))),
					G: uint8(math.Round(math.Min(255, sg/sa))),
					B: uint8(math.Round(math.Min(255, sb/sa))),
					A: uint8(math.Round(math.Min(255, (sa/4.0)*255.0))),
				})
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

type resItem struct {
	resType uint32
	resID   uint32
	langID  uint32
	data    []byte
}

func buildGroupIcon(sizes []int, pngs [][]byte, firstID uint16) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))            // idReserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))            // idType (icon)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(sizes)))   // idCount
	for i, sz := range sizes {
		w := byte(sz)
		if sz >= 256 {
			w = 0
		}
		buf.WriteByte(w)                                               // bWidth
		buf.WriteByte(w)                                               // bHeight
		buf.WriteByte(0)                                               // bColorCount
		buf.WriteByte(0)                                               // bReserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))         // wPlanes
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))        // wBitCount
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pngs[i])))
		_ = binary.Write(&buf, binary.LittleEndian, firstID+uint16(i)) // nID
	}
	return buf.Bytes()
}

// buildCOFFRsrc creates a valid IMAGE_FILE_MACHINE_AMD64 COFF .syso with a single .rsrc section.
func buildCOFFRsrc(items []resItem) []byte {
	// Group items: type -> id -> lang -> item
	typeMap := map[uint32]map[uint32]map[uint32][]byte{}
	for _, it := range items {
		if typeMap[it.resType] == nil {
			typeMap[it.resType] = map[uint32]map[uint32][]byte{}
		}
		if typeMap[it.resType][it.resID] == nil {
			typeMap[it.resType][it.resID] = map[uint32][]byte{}
		}
		typeMap[it.resType][it.resID][it.langID] = it.data
	}
	sortedKeys := func(m interface{}) []uint32 {
		var ks []uint32
		switch v := m.(type) {
		case map[uint32]map[uint32]map[uint32][]byte:
			for k := range v {
				ks = append(ks, k)
			}
		case map[uint32]map[uint32][]byte:
			for k := range v {
				ks = append(ks, k)
			}
		case map[uint32][]byte:
			for k := range v {
				ks = append(ks, k)
			}
		}
		sort.Slice(ks, func(i, j int) bool { return ks[i] < ks[j] })
		return ks
	}

	// Calculate directory sizes:
	// Level 1 (root): 16 + 8*numTypes
	types := sortedKeys(typeMap)
	off := uint32(16 + 8*len(types))
	typeDirOff := map[uint32]uint32{}
	for _, t := range types {
		typeDirOff[t] = off
		off += uint32(16 + 8*len(typeMap[t]))
	}
	type typeIDKey struct{ t, id uint32 }
	langDirOff := map[typeIDKey]uint32{}
	for _, t := range types {
		for _, id := range sortedKeys(typeMap[t]) {
			langDirOff[typeIDKey{t, id}] = off
			off += uint32(16 + 8*len(typeMap[t][id]))
		}
	}
	type leafKey struct{ t, id, lang uint32 }
	dataEntryOff := map[leafKey]uint32{}
	var leafOrder []leafKey
	for _, t := range types {
		for _, id := range sortedKeys(typeMap[t]) {
			for _, lang := range sortedKeys(typeMap[t][id]) {
				k := leafKey{t, id, lang}
				dataEntryOff[k] = off
				leafOrder = append(leafOrder, k)
				off += 16 // IMAGE_RESOURCE_DATA_ENTRY
			}
		}
	}
	align4 := func(n uint32) uint32 { return (n + 3) &^ 3 }
	payloadOff := map[leafKey]uint32{}
	for _, k := range leafOrder {
		off = align4(off)
		payloadOff[k] = off
		off += uint32(len(typeMap[k.t][k.id][k.lang]))
	}
	rsrcSize := align4(off)

	rsrc := make([]byte, rsrcSize)
	writeDirHeader := func(pos uint32, idCount uint16) {
		binary.LittleEndian.PutUint16(rsrc[pos+14:pos+16], idCount)
	}
	writeDirEntry := func(pos, nameOrID, target uint32, isDir bool) {
		binary.LittleEndian.PutUint32(rsrc[pos:pos+4], nameOrID)
		val := target
		if isDir {
			val |= 0x80000000
		}
		binary.LittleEndian.PutUint32(rsrc[pos+4:pos+8], val)
	}

	// Write root directory
	writeDirHeader(0, uint16(len(types)))
	for i, t := range types {
		writeDirEntry(uint32(16+i*8), t, typeDirOff[t], true)
	}
	// Write ID directories
	for _, t := range types {
		base := typeDirOff[t]
		ids := sortedKeys(typeMap[t])
		writeDirHeader(base, uint16(len(ids)))
		for i, id := range ids {
			writeDirEntry(base+uint32(16+i*8), id, langDirOff[typeIDKey{t, id}], true)
		}
	}
	// Write Lang directories
	for _, t := range types {
		for _, id := range sortedKeys(typeMap[t]) {
			base := langDirOff[typeIDKey{t, id}]
			langs := sortedKeys(typeMap[t][id])
			writeDirHeader(base, uint16(len(langs)))
			for i, lang := range langs {
				writeDirEntry(base+uint32(16+i*8), lang, dataEntryOff[leafKey{t, id, lang}], false)
			}
		}
	}
	// Write IMAGE_RESOURCE_DATA_ENTRY + payloads + collect relocations
	var relocOffsets []uint32
	for _, k := range leafOrder {
		eOff := dataEntryOff[k]
		pOff := payloadOff[k]
		data := typeMap[k.t][k.id][k.lang]
		binary.LittleEndian.PutUint32(rsrc[eOff:eOff+4], pOff)
		binary.LittleEndian.PutUint32(rsrc[eOff+4:eOff+8], uint32(len(data)))
		copy(rsrc[pOff:], data)
		relocOffsets = append(relocOffsets, eOff)
	}

	// Assemble COFF object file:
	//   [0..20)    IMAGE_FILE_HEADER (20 bytes)
	//   [20..60)   IMAGE_SECTION_HEADER ".rsrc" (40 bytes)
	//   [60..60+r) Raw .rsrc bytes
	//   [relocPos) IMAGE_RELOCATION * len(relocOffsets) (10 bytes each)
	//   [symPos)   1 IMAGE_SYMBOL ".rsrc" (18 bytes) + 4-byte empty string table
	const hdrSize = 20
	const secHdrSize = 40
	rawPos := uint32(hdrSize + secHdrSize)
	relocPos := rawPos + rsrcSize
	symPos := relocPos + uint32(len(relocOffsets)*10)

	var out bytes.Buffer
	// IMAGE_FILE_HEADER
	_ = binary.Write(&out, binary.LittleEndian, uint16(0x8664)) // IMAGE_FILE_MACHINE_AMD64
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))      // NumberOfSections
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))      // TimeDateStamp
	_ = binary.Write(&out, binary.LittleEndian, symPos)         // PointerToSymbolTable
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))      // NumberOfSymbols
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))      // SizeOfOptionalHeader
	_ = binary.Write(&out, binary.LittleEndian, uint16(0x0004)) // IMAGE_FILE_LINE_NUMS_STRIPPED

	// IMAGE_SECTION_HEADER
	var secName [8]byte
	copy(secName[:], ".rsrc")
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                  // VirtualSize
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                  // VirtualAddress
	_ = binary.Write(&out, binary.LittleEndian, rsrcSize)                   // SizeOfRawData
	_ = binary.Write(&out, binary.LittleEndian, rawPos)                     // PointerToRawData
	_ = binary.Write(&out, binary.LittleEndian, relocPos)                   // PointerToRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                  // PointerToLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(relocOffsets)))  // NumberOfRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                  // NumberOfLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x40000040))         // INITIALIZED_DATA | MEM_READ

	// Section data
	out.Write(rsrc)

	// Relocations (IMAGE_REL_AMD64_ADDR32NB = 0x0003 pointing at symbol index 0)
	for _, rOff := range relocOffsets {
		_ = binary.Write(&out, binary.LittleEndian, rOff)
		_ = binary.Write(&out, binary.LittleEndian, uint32(0))
		_ = binary.Write(&out, binary.LittleEndian, uint16(0x0003))
	}

	// Symbol table: 1 section symbol ".rsrc"
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(&out, binary.LittleEndian, int16(1))  // SectionNumber (1-based)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // Type
	out.WriteByte(3)                                       // StorageClass = IMAGE_SYM_CLASS_STATIC
	out.WriteByte(0)                                       // NumberOfAuxSymbols

	// Empty COFF string table (length = 4)
	_ = binary.Write(&out, binary.LittleEndian, uint32(4))

	return out.Bytes()
}

func main() {
	outPath := flag.String("out", "cmd/rclone-relay/rsrc_windows_amd64.syso", "output .syso path")
	flag.Parse()

	sizes := []int{16, 32, 48, 256}
	pngs := make([][]byte, len(sizes))
	var items []resItem
	for i, sz := range sizes {
		pngs[i] = renderIconPNG(sz)
		items = append(items, resItem{
			resType: 3, // RT_ICON
			resID:   uint32(i + 1),
			langID:  0x0409,
			data:    pngs[i],
		})
	}
	items = append(items, resItem{
		resType: 14, // RT_GROUP_ICON
		resID:   1,
		langID:  0x0409,
		data:    buildGroupIcon(sizes, pngs, 1),
	})
	items = append(items, resItem{
		resType: 24, // RT_MANIFEST
		resID:   1,
		langID:  0x0409,
		data:    []byte(appManifestXML),
	})

	coff := buildCOFFRsrc(items)
	if err := os.WriteFile(*outPath, coff, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", *outPath, err)
		os.Exit(1)
	}
	fmt.Printf("Generated %s (%d bytes, %d icon sizes + ComCtl32 v6 PerMonitorV2 manifest)\n", *outPath, len(coff), len(sizes))
}
