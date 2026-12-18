package format

import "github.com/lcmps/chdman-go/internal/crc16"

var crc16Table = crc16.MakeTable(0x1021)

// crc16Init is the initial CRC-16 value.
const crc16Init = 0xffff

// crc16Update continues a CRC-16 over b.
func crc16Update(crc uint16, b []byte) uint16 { return crc16.Update(crc, crc16Table, b) }

// CRC16 returns the CRC-16/CCITT-FALSE checksum (polynomial 0x1021, initial
// value 0xffff) that CHD uses for map and hunk checks.
//
// Matches MAME's crc16_creator (BSD-3-Clause); see NOTICE.
func CRC16(b []byte) uint16 { return crc16Update(crc16Init, b) }
