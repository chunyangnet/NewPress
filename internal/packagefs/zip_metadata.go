package packagefs

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
)

// ValidateZIPCentralDirectory checks the actual record count and byte extent
// without allocating names, comments or extra fields. Callers must first bound
// count and size and verify that offset+size is the selected ordinary ZIP end
// record. archive/zip otherwise reads until a bad header and accepts counts
// modulo 65536, even when the end record declares a much smaller directory.
func ValidateZIPCentralDirectory(reader io.ReaderAt, offset, size int64, count int) error {
	if offset < 0 || size < 0 || count < 0 || offset > math.MaxInt64-size {
		return errors.New("ZIP central directory bounds are invalid")
	}
	end := offset + size
	var header [46]byte
	for range count {
		if end-offset < int64(len(header)) {
			return errors.New("ZIP central directory record count or size is inconsistent")
		}
		if _, err := reader.ReadAt(header[:], offset); err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(header[:4]) != 0x02014b50 {
			return errors.New("ZIP central directory record signature is invalid")
		}
		variable := int64(binary.LittleEndian.Uint16(header[28:30])) +
			int64(binary.LittleEndian.Uint16(header[30:32])) +
			int64(binary.LittleEndian.Uint16(header[32:34]))
		offset += int64(len(header))
		if variable > end-offset {
			return errors.New("ZIP central directory record exceeds its declared extent")
		}
		offset += variable
	}
	if offset != end {
		return errors.New("ZIP central directory record count or size is inconsistent")
	}
	// Go also probes for a ZIP64 locator when the ordinary directory size is
	// exactly 65535. Do not let that probe replace the metadata checked above.
	if size == 0xffff {
		var signature [4]byte
		if _, err := reader.ReadAt(signature[:], end-20); err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(signature[:]) == 0x07064b50 {
			return errors.New("ZIP64 central directory is not supported")
		}
	}
	return nil
}
