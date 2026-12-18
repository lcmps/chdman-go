// Package crc16 computes MSB-first (non-reflected) 16-bit CRCs eight bytes
// at a time, for the CRC-16/CCITT-FALSE of CHD hunks and maps and the
// CRC-16 of FLAC frames.
package crc16

import "encoding/binary"

// Table holds slicing-by-8 tables for one polynomial: row k gives the CRC
// contribution of a byte followed by k zero bytes.
type Table [8][256]uint16

// MakeTable returns the tables for poly.
func MakeTable(poly uint16) *Table {
	t := new(Table)
	for i := range 256 {
		c := uint16(i) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ poly
			} else {
				c <<= 1
			}
		}
		t[0][i] = c
	}
	for k := 1; k < 8; k++ {
		for i := range 256 {
			prev := t[k-1][i]
			t[k][i] = prev<<8 ^ t[0][prev>>8]
		}
	}
	return t
}

// Update continues crc over b.
func Update(crc uint16, t *Table, b []byte) uint16 {
	for len(b) >= 8 {
		v := binary.BigEndian.Uint64(b) ^ uint64(crc)<<48
		crc = t[7][byte(v>>56)] ^ t[6][byte(v>>48)] ^ t[5][byte(v>>40)] ^ t[4][byte(v>>32)] ^
			t[3][byte(v>>24)] ^ t[2][byte(v>>16)] ^ t[1][byte(v>>8)] ^ t[0][byte(v)]
		b = b[8:]
	}
	for _, v := range b {
		crc = crc<<8 ^ t[0][byte(crc>>8)^v]
	}
	return crc
}
