// SPDX-License-Identifier: Apache-2.0

// Package bits reads and writes fields of the structures that a card shares with its driver. They are described as runs of
// bits, counted from the most significant one of the first byte.
package bits

// Field is where a run of up to 64 bits is.
type Field struct{ At, Size int }

// In is a field of a structure that starts at the given bit of a larger one.
func (f Field) In(at int) Field { return Field{at + f.At, f.Size} }

// Get reads a field. What is beyond the end is 0, as a driver may leave out what it does not set.
func (f Field) Get(b []byte) (v uint64) {
	for at, end := f.At, f.At+f.Size; at < end; {
		n := min(8-at&7, end-at)
		var part byte
		if at>>3 < len(b) {
			part = b[at>>3] >> (8 - at&7 - n) & (1<<n - 1)
		}
		v, at = v<<n|uint64(part), at+n
	}
	return v
}

// Put writes a field, but for what is beyond the end.
func (f Field) Put(b []byte, v uint64) {
	for end := f.At + f.Size; end > f.At; {
		n := min((end-1)&7+1, end-f.At)
		if at := (end - 1) >> 3; at < len(b) {
			shift := 7 - (end-1)&7
			mask := byte(1<<n-1) << shift
			b[at] = b[at]&^mask | byte(v)<<shift&mask
		}
		v, end = v>>n, end-n
	}
}
