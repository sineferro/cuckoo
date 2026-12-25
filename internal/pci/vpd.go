// SPDX-License-Identifier: Apache-2.0

package pci

// Field is a keyword of the vital product data with its value.
type Field struct{ Key, Value string }

// VPD writes vital product data: a name, and fields that can only be read. A field is at most 255 bytes, and a key is two.
func VPD(name string, fields []Field) []byte {
	const nameTag, readTag, endTag = 0x82, 0x90, 0x78
	resource := func(out []byte, tag byte, data []byte) []byte {
		return append(append(out, tag, byte(len(data)), byte(len(data)>>8)), data...)
	}
	b := resource(nil, nameTag, []byte(name))
	var read []byte
	for _, f := range fields {
		read = append(append(read, f.Key[0], f.Key[1], byte(len(f.Value))), f.Value...)
	}
	// The checksum's field has room to spare up to a whole number of words with the end tag: some tools fail on less.
	const headers, checksumField = 3 + 3, 4
	spare := -(headers + len(name) + len(read) + checksumField + 1) & 3
	read = append(read, 'R', 'V', byte(1+spare), 0)
	checksum := headers + len(name) + len(read) - 1
	b = resource(b, readTag, append(read, make([]byte, spare)...))
	sum := byte(0)
	for _, v := range b {
		sum += v
	}
	b[checksum] = -sum
	return append(b, endTag)
}
