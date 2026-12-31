// Command elfstrip drops the debug information of 64-bit little-endian ELF
// programs, for any architecture: everything after the last byte the system
// loads. What runs is the same byte
// for byte. The upstream Prometheus and SNMP Exporter builds carry as much
// debug information as program.
package main

import (
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: elfstrip PROGRAM...")
		os.Exit(2)
	}
	for _, path := range os.Args[1:] {
		if err := strip(path); err != nil {
			fmt.Fprintf(os.Stderr, "elfstrip: %s: %v\n", path, err)
			os.Exit(1)
		}
	}
}

func strip(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	out, err := stripped(raw)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, info.Mode())
}

// Sizes and offsets of the ELF64 header.
const (
	headerSize  = 64
	sectionSize = 64
	shoffAt     = 40
	shnumAt     = 60 // e_shnum, e_shstrndx
)

func stripped(raw []byte) ([]byte, error) {
	f, err := elf.NewFile(readerAt(raw))
	if err != nil {
		return nil, err
	}
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB {
		return nil, errors.New("not a 64-bit little-endian program")
	}
	end := uint64(headerSize)
	for _, p := range f.Progs {
		end = max(end, p.Off+p.Filesz)
	}
	phend := binary.LittleEndian.Uint64(raw[32:]) + uint64(binary.LittleEndian.Uint16(raw[54:]))*uint64(binary.LittleEndian.Uint16(raw[56:]))
	end = max(end, phend)
	if len(f.Progs) == 0 || end > uint64(len(raw)) {
		return nil, errors.New("no program segments")
	}
	out := append([]byte(nil), raw[:end]...)
	// What the kept sections are (tools read the build information of a Go
	// program through them), and their names.
	table := make([]byte, sectionSize) // the first entry is empty
	names := []byte{0}
	add := func(name string, entry []byte) {
		binary.LittleEndian.PutUint32(entry, uint32(len(names)))
		names = append(append(names, name...), 0)
		table = append(table, entry...)
	}
	shoff := binary.LittleEndian.Uint64(raw[shoffAt:])
	for i, s := range f.Sections {
		if s.Flags&elf.SHF_ALLOC == 0 {
			continue
		}
		at := shoff + uint64(i)*sectionSize
		entry := append([]byte(nil), raw[at:at+sectionSize]...)
		clear(entry[40:48]) // sh_link and sh_info count in the old table
		add(s.Name, entry)
	}
	entry := make([]byte, sectionSize)
	binary.LittleEndian.PutUint32(entry[4:], uint32(elf.SHT_STRTAB))
	binary.LittleEndian.PutUint64(entry[24:], uint64(len(out)))
	binary.LittleEndian.PutUint64(entry[48:], 1)
	add(".shstrtab", entry)
	binary.LittleEndian.PutUint64(table[len(table)-sectionSize+32:], uint64(len(names)))
	out = append(out, names...)
	out = append(out, make([]byte, (8-len(out)%8)%8)...)
	binary.LittleEndian.PutUint64(out[shoffAt:], uint64(len(out)))
	n := len(table) / sectionSize
	binary.LittleEndian.PutUint16(out[shnumAt:], uint16(n))
	binary.LittleEndian.PutUint16(out[shnumAt+2:], uint16(n-1))
	return append(out, table...), nil
}

type readerAt []byte

func (r readerAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= int64(len(r)) {
		return 0, errors.New("read past the end")
	}
	n := copy(p, r[off:])
	if n < len(p) {
		return n, errors.New("read past the end")
	}
	return n, nil
}
