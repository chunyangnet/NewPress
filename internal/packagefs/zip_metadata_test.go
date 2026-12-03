package packagefs

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func zipMetadataFixture(t *testing.T, comment string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	if err := writer.SetComment(comment); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first.txt", "second.txt"} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestZIPPreflightChecksActualCentralDirectory(t *testing.T) {
	for _, mode := range []string{"too-few-records", "too-many-records", "short-directory", "truncated-variable-fields", "bad-record-signature", "trailing-directory-bytes"} {
		t.Run(mode, func(t *testing.T) {
			payload := zipMetadataFixture(t, "")
			footer := payload[len(payload)-22:]
			start := int(binary.LittleEndian.Uint32(footer[16:20]))
			switch mode {
			case "too-few-records", "too-many-records":
				count := uint16(1)
				if mode == "too-many-records" {
					count = 3
				}
				binary.LittleEndian.PutUint16(footer[8:10], count)
				binary.LittleEndian.PutUint16(footer[10:12], count)
			case "short-directory":
				binary.LittleEndian.PutUint32(footer[12:16], 46)
			case "truncated-variable-fields":
				binary.LittleEndian.PutUint16(payload[start+30:start+32], 0xffff)
			case "bad-record-signature":
				payload[start] = 0
			case "trailing-directory-bytes":
				size := binary.LittleEndian.Uint32(footer[12:16])
				footer = bytes.Clone(footer)
				binary.LittleEndian.PutUint32(footer[12:16], size+8)
				payload = append(payload[:len(payload)-22], make([]byte, 8)...)
				payload = append(payload, footer...)
			}
			path := filepath.Join(t.TempDir(), "metadata.zip")
			if err := os.WriteFile(path, payload, 0600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := preflightZIP(file, int64(len(payload)), 2000); err == nil {
				t.Fatal("inconsistent directory reached the allocating ZIP parser")
			}
		})
	}
}

func TestZIPPreflightPreservesOrdinaryPrefixesAndComments(t *testing.T) {
	for _, prefix := range []string{"", "ordinary archive prefix\n"} {
		for _, comment := range []string{"", "ordinary comment", string(bytes.Repeat([]byte{'c'}, 65535))} {
			t.Run(fmt.Sprintf("prefix-%d/comment-%d", len(prefix), len(comment)), func(t *testing.T) {
				payload := append([]byte(prefix), zipMetadataFixture(t, comment)...)
				path := filepath.Join(t.TempDir(), "valid.zip")
				if err := os.WriteFile(path, payload, 0600); err != nil {
					t.Fatal(err)
				}
				file, reader, err := OpenZIP(path, 1<<20, 2)
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				if len(reader.File) != 2 || reader.Comment != comment {
					t.Fatal("valid archive metadata changed")
				}
				for _, entry := range reader.File {
					stream, err := entry.Open()
					if err != nil {
						t.Fatal(err)
					}
					body, readErr := io.ReadAll(stream)
					closeErr := stream.Close()
					if readErr != nil || closeErr != nil || string(body) != entry.Name {
						t.Fatal("prefixed entry changed", readErr, closeErr)
					}
				}
			})
		}
	}
}

func TestZIPPreflightRejectsAmbiguousCommentEndRecord(t *testing.T) {
	comment := make([]byte, 25)
	binary.LittleEndian.PutUint32(comment, 0x06054b50)
	payload := zipMetadataFixture(t, string(comment))
	path := filepath.Join(t.TempDir(), "comment.zip")
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := preflightZIP(file, int64(len(payload)), 2000); err == nil {
		t.Fatal("preflight and ZIP parser may select different end records")
	}
}

func TestZIPCentralDirectory65535Bytes(t *testing.T) {
	directory := make([]byte, 65535)
	binary.LittleEndian.PutUint32(directory, 0x02014b50)
	binary.LittleEndian.PutUint16(directory[28:30], 1)
	binary.LittleEndian.PutUint16(directory[32:34], 65535-47)
	directory[46] = 'x'
	if err := ValidateZIPCentralDirectory(bytes.NewReader(directory), 0, int64(len(directory)), 1); err != nil {
		t.Fatal("ordinary directory at ZIP64 probe size was rejected", err)
	}
	binary.LittleEndian.PutUint32(directory[len(directory)-20:], 0x07064b50)
	if err := ValidateZIPCentralDirectory(bytes.NewReader(directory), 0, int64(len(directory)), 1); err == nil {
		t.Fatal("ZIP64 locator can override validated ordinary metadata")
	}
}

func TestZIPPreflightRejectsModuloRecordCount(t *testing.T) {
	const count, recordSize = 65537, 47
	payload := make([]byte, count*recordSize+22)
	for i := range count {
		header := payload[i*recordSize : (i+1)*recordSize]
		binary.LittleEndian.PutUint32(header, 0x02014b50)
		binary.LittleEndian.PutUint16(header[28:30], 1)
		header[46] = 'x'
	}
	footer := payload[count*recordSize:]
	binary.LittleEndian.PutUint32(footer, 0x06054b50)
	binary.LittleEndian.PutUint16(footer[8:10], 1)
	binary.LittleEndian.PutUint16(footer[10:12], 1)
	for _, size := range []uint32{recordSize, count * recordSize} {
		binary.LittleEndian.PutUint32(footer[12:16], size)
		path := filepath.Join(t.TempDir(), "count.zip")
		if err := os.WriteFile(path, payload, 0600); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = preflightZIP(file, int64(len(payload)), 2000)
		_ = file.Close()
		if err == nil {
			t.Fatal("modulo file count was accepted before parsing")
		}
	}
}
