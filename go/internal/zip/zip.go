// Package zip: minimal ZIP archives (port of server/zip.js), deflate and UTF-8 names, with the same headers as Node
// wrote (the deflated bytes differ, zlib and Go compress differently): they pack the Thunderbird extension (an .xpi is a zip), the data export and an item's documents.
// Unzip reads archives without encryption or ZIP64 (those made here, or with the common tools).
package zip

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

const dosDate = (0 << 9) | (1 << 5) | 1 // 1 January 1980: the date does not matter, but 0 is not valid

// File is one entry of an archive.
type File struct {
	Name string
	Data []byte
}

func deflate(data []byte) []byte {
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.DefaultCompression)
	w.Write(data)
	w.Close()
	return buf.Bytes()
}

// Zip packs files.
func Zip(files []File) []byte {
	var parts, central bytes.Buffer
	le := binary.LittleEndian
	offset := 0
	for _, f := range files {
		name := []byte(f.Name)
		// PDFs, images and firmware often do not compress: then they are stored as they are.
		packed := deflate(f.Data)
		method := uint16(0)
		comp := f.Data
		if len(packed) < len(f.Data) {
			method, comp = 8, packed
		}
		crc := crc32.ChecksumIEEE(f.Data)
		local := make([]byte, 30)
		le.PutUint32(local[0:], 0x04034b50)
		le.PutUint16(local[4:], 20)     // version needed
		le.PutUint16(local[6:], 0x0800) // UTF-8 names
		le.PutUint16(local[8:], method) // deflate or no compression
		le.PutUint16(local[12:], dosDate)
		le.PutUint32(local[14:], crc)
		le.PutUint32(local[18:], uint32(len(comp)))
		le.PutUint32(local[22:], uint32(len(f.Data)))
		le.PutUint16(local[26:], uint16(len(name)))
		parts.Write(local)
		parts.Write(name)
		parts.Write(comp)

		c := make([]byte, 46)
		le.PutUint32(c[0:], 0x02014b50)
		le.PutUint16(c[4:], 20)
		le.PutUint16(c[6:], 20)
		le.PutUint16(c[8:], 0x0800)
		le.PutUint16(c[10:], method)
		le.PutUint16(c[14:], dosDate)
		le.PutUint32(c[16:], crc)
		le.PutUint32(c[20:], uint32(len(comp)))
		le.PutUint32(c[24:], uint32(len(f.Data)))
		le.PutUint16(c[28:], uint16(len(name)))
		le.PutUint32(c[42:], uint32(offset))
		central.Write(c)
		central.Write(name)
		offset += len(local) + len(name) + len(comp)
	}
	end := make([]byte, 22)
	le.PutUint32(end[0:], 0x06054b50)
	le.PutUint16(end[8:], uint16(len(files)))
	le.PutUint16(end[10:], uint16(len(files)))
	le.PutUint32(end[12:], uint32(central.Len()))
	le.PutUint32(end[16:], uint32(offset))
	parts.Write(central.Bytes())
	parts.Write(end)
	return parts.Bytes()
}

// Entry reads one file of an archive (decompressed only when called).
type Entry func() ([]byte, error)

var errNotZip = errors.New("The file is not a zip archive")
var errDamaged = errors.New("Damaged zip archive")

// Unzip lists an archive's files: name → content, in the archive's order (Names).
func Unzip(buf []byte) (files map[string]Entry, names []string, err error) {
	defer func() {
		// A truncated archive reads out of bounds: the same error as a damaged one.
		if e := recover(); e != nil {
			files, names, err = nil, nil, errDamaged
		}
	}()
	le := binary.LittleEndian
	end := -1
	for i := len(buf) - 22; i >= max(0, len(buf)-65557); i-- {
		if le.Uint32(buf[i:]) == 0x06054b50 {
			end = i
			break
		}
	}
	if end < 0 {
		return nil, nil, errNotZip
	}
	count := int(le.Uint16(buf[end+10:]))
	p := int(le.Uint32(buf[end+16:]))
	files = map[string]Entry{}
	for i := 0; i < count; i++ {
		if le.Uint32(buf[p:]) != 0x02014b50 {
			return nil, nil, errDamaged
		}
		method := le.Uint16(buf[p+10:])
		size := int(le.Uint32(buf[p+20:]))
		nameLen := int(le.Uint16(buf[p+28:]))
		extraLen := int(le.Uint16(buf[p+30:]))
		commentLen := int(le.Uint16(buf[p+32:]))
		offset := int(le.Uint32(buf[p+42:]))
		name := string(buf[p+46 : p+46+nameLen])
		start := offset + 30 + int(le.Uint16(buf[offset+26:])) + int(le.Uint16(buf[offset+28:]))
		raw := buf[start:min(start+size, len(buf))]
		files[name] = func() ([]byte, error) {
			switch method {
			case 0:
				return raw, nil
			case 8:
				return io.ReadAll(flate.NewReader(bytes.NewReader(raw)))
			}
			return nil, fmt.Errorf("Unsupported compression in %s", name)
		}
		names = append(names, name)
		p += 46 + nameLen + extraLen + commentLen
	}
	return files, names, nil
}
