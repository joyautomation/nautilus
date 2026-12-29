// Package crc is the CRC-16 of a Modbus RTU frame, shared by the driver
// (modbus) and the bench slave (modbus/slave), which may not import it.
package crc

import "encoding/binary"

// Sum is the Modbus CRC (polynomial 0xA001 reflected, initial 0xFFFF).
func Sum(b []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, c := range b {
		crc ^= uint16(c)
		for range 8 {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// Append adds the CRC of b[start:] to b, low byte first as on the wire.
func Append(b []byte, start int) []byte {
	return binary.LittleEndian.AppendUint16(b, Sum(b[start:]))
}

// Valid reports whether frame ends in its own CRC.
func Valid(frame []byte) bool {
	n := len(frame) - 2
	return n > 0 && Sum(frame[:n]) == binary.LittleEndian.Uint16(frame[n:])
}
