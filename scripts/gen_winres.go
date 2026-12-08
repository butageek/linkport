//go:build ignore

// Pure-Go Windows .syso icon resource generator (zero CGO, zero mingw-w64).
// Reads a multi-size .ico file and writes an amd64/arm64 COFF .rsrc object
// with RT_ICON (3) and RT_GROUP_ICON (14, ID=1) so Go links the icon directly
// into Windows executables (used by DefaultIcon "<exe>,0", Explorer, Start Menu).
//
// Usage:
//
//	go run ./scripts/gen_winres.go -ico resources/icon.ico -arch amd64 -out cmd/linkport/rsrc_windows_amd64.syso
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"sort"
)

func main() {
	icoPath := flag.String("ico", "resources/icon.ico", "input .ico file")
	arch := flag.String("arch", "amd64", "target GOARCH (amd64 or arm64)")
	outPath := flag.String("out", "", "output .syso file")
	flag.Parse()

	if *outPath == "" {
		fmt.Fprintln(os.Stderr, "-out is required")
		os.Exit(1)
	}
	icoData, err := os.ReadFile(*icoPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read %s: %v\n", *icoPath, err)
		os.Exit(1)
	}
	syso, err := buildIconSyso(icoData, *arch)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build syso: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*outPath, syso, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", *outPath, err)
		os.Exit(1)
	}
}

func buildIconSyso(ico []byte, goarch string) ([]byte, error) {
	var machine, relocType uint16
	switch goarch {
	case "amd64":
		machine, relocType = 0x8664, 0x0003 // IMAGE_REL_AMD64_ADDR32NB
	case "arm64":
		machine, relocType = 0xAA64, 0x0002 // IMAGE_REL_ARM64_ADDR32NB
	default:
		return nil, fmt.Errorf("unsupported arch %q", goarch)
	}

	if len(ico) < 6 {
		return nil, fmt.Errorf("ico too short")
	}
	le := binary.LittleEndian
	reserved := le.Uint16(ico[0:2])
	typ := le.Uint16(ico[2:4])
	count := int(le.Uint16(ico[4:6]))
	if reserved != 0 || typ != 1 || count == 0 {
		return nil, fmt.Errorf("invalid ico header")
	}
	if len(ico) < 6+count*16 {
		return nil, fmt.Errorf("truncated ico directory")
	}

	const (
		rtIcon      uint16 = 3
		rtGroupIcon uint16 = 14
		langENUS    uint32 = 0x0409
	)

	res := map[uint16]map[uint16][]byte{
		rtIcon: {},
	}
	var group bytes.Buffer
	_ = binary.Write(&group, le, [3]uint16{0, 1, uint16(count)})

	for i := range count {
		off := 6 + i*16
		entry := ico[off : off+16]
		size := int(le.Uint32(entry[8:12]))
		dataOff := int(le.Uint32(entry[12:16]))
		if dataOff < 0 || size <= 0 || dataOff+size > len(ico) {
			return nil, fmt.Errorf("ico entry %d out of bounds", i)
		}
		id := uint16(i + 1)
		res[rtIcon][id] = ico[dataOff : dataOff+size]
		// GRPICONDIRENTRY is the first 12 bytes of ICONDIRENTRY + 2-byte resource ID.
		group.Write(entry[:12])
		_ = binary.Write(&group, le, id)
	}
	res[rtGroupIcon] = map[uint16][]byte{1: group.Bytes()}

	// Build 3-level Windows .rsrc directory tree: Type -> ID -> Language -> DataEntry -> Data.
	types := sortedKeys(res)
	dirSize := func(n int) int { return 16 + 8*n }
	treeBytes := dirSize(len(types))
	totalItems := 0
	for _, t := range types {
		n := len(res[t])
		treeBytes += dirSize(n) + n*dirSize(1)
		totalItems += n
	}
	entriesOff := treeBytes
	dataOff := entriesOff + 16*totalItems

	rsrc := make([]byte, dataOff)
	var dataBuf bytes.Buffer
	var relocs []uint32

	setDirCount := func(at, n int) {
		le.PutUint16(rsrc[at+14:], uint16(n))
	}

	setDirCount(0, len(types))
	nextDir := dirSize(len(types))
	entryPos := entriesOff

	for i, t := range types {
		le.PutUint32(rsrc[16+8*i:], uint32(t))
		le.PutUint32(rsrc[16+8*i+4:], uint32(nextDir)|0x80000000)

		ids := sortedKeys(res[t])
		idDir := nextDir
		setDirCount(idDir, len(ids))
		nextDir += dirSize(len(ids))

		for j, id := range ids {
			le.PutUint32(rsrc[idDir+16+8*j:], uint32(id))
			le.PutUint32(rsrc[idDir+16+8*j+4:], uint32(nextDir)|0x80000000)

			langDir := nextDir
			setDirCount(langDir, 1)
			le.PutUint32(rsrc[langDir+16:], langENUS)
			le.PutUint32(rsrc[langDir+20:], uint32(entryPos))
			nextDir += dirSize(1)

			for dataBuf.Len()%8 != 0 {
				dataBuf.WriteByte(0)
			}
			blob := res[t][id]
			le.PutUint32(rsrc[entryPos:], uint32(dataOff+dataBuf.Len()))
			le.PutUint32(rsrc[entryPos+4:], uint32(len(blob)))
			relocs = append(relocs, uint32(entryPos))
			dataBuf.Write(blob)
			entryPos += 16
		}
	}
	rsrc = append(rsrc, dataBuf.Bytes()...)

	// Assemble minimal COFF object with one .rsrc section + 1 section symbol + relocations.
	const (
		coffHdrSize = 20
		secHdrSize  = 40
	)
	rawDataPtr := uint32(coffHdrSize + secHdrSize)
	relocPtr := rawDataPtr + uint32(len(rsrc))
	symTabPtr := relocPtr + uint32(len(relocs)*10)

	var out bytes.Buffer
	// COFF file header
	_ = binary.Write(&out, le, machine)
	_ = binary.Write(&out, le, uint16(1))      // NumberOfSections
	_ = binary.Write(&out, le, uint32(0))      // TimeDateStamp
	_ = binary.Write(&out, le, symTabPtr)      // PointerToSymbolTable
	_ = binary.Write(&out, le, uint32(1))      // NumberOfSymbols
	_ = binary.Write(&out, le, uint16(0))      // SizeOfOptionalHeader
	_ = binary.Write(&out, le, uint16(0x0104)) // Characteristics (LINE_NUMS_STRIPPED | 32BIT/standard)

	// Section header: ".rsrc\0\0\0"
	out.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&out, le, uint32(0))           // VirtualSize
	_ = binary.Write(&out, le, uint32(0))           // VirtualAddress
	_ = binary.Write(&out, le, uint32(len(rsrc)))   // SizeOfRawData
	_ = binary.Write(&out, le, rawDataPtr)          // PointerToRawData
	_ = binary.Write(&out, le, relocPtr)            // PointerToRelocations
	_ = binary.Write(&out, le, uint32(0))           // PointerToLinenumbers
	_ = binary.Write(&out, le, uint16(len(relocs))) // NumberOfRelocations
	_ = binary.Write(&out, le, uint16(0))           // NumberOfLinenumbers
	_ = binary.Write(&out, le, uint32(0x40000040))  // IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ

	// Section raw data
	out.Write(rsrc)

	// Relocation table (10 bytes each, referencing symbol index 0 = .rsrc)
	for _, off := range relocs {
		_ = binary.Write(&out, le, off)
		_ = binary.Write(&out, le, uint32(0))
		_ = binary.Write(&out, le, relocType)
	}

	// Symbol table: 1 symbol for ".rsrc" (18 bytes) + 4-byte empty string table size
	out.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&out, le, uint32(0)) // Value
	_ = binary.Write(&out, le, int16(1))  // SectionNumber (1-based)
	_ = binary.Write(&out, le, uint16(0)) // Type
	out.WriteByte(3)                      // IMAGE_SYM_CLASS_STATIC
	out.WriteByte(0)                      // NumberOfAuxSymbols
	_ = binary.Write(&out, le, uint32(4)) // Empty string table size

	return out.Bytes(), nil
}

func sortedKeys[V any](m map[uint16]V) []uint16 {
	keys := make([]uint16, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}
